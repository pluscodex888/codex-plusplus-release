import {
  createDecipheriv,
  createCipheriv,
  createECDH,
  createPrivateKey,
  hkdfSync,
  randomBytes,
  sign,
  KeyObject,
} from 'node:crypto';
import {
  decodeTerminalRouteEnvelopeV1,
  decodeTerminalRouteJsonV1,
  encodeTerminalRouteEnvelopeV1,
  encodeTerminalRouteJsonV1,
  MobileRequestEnvelopeSchemaV1,
  TerminalRouteCiphertextSchemaV1,
  TerminalRouteHelloSchemaV1,
  TerminalRouteKindV1,
  type MobileEventEnvelopeV1,
  type MobileResponseEnvelopeV1,
  type TerminalRouteEnvelopeV1,
} from '@codex-mobile/protocol';
import type {
  DecodedTerminalRouteEnvelopeV1,
  TerminalRouteEnvelopeCodecV1,
} from './terminal-ipc-host-app.js';
import { TerminalRouteCodecRevocationErrorV1 } from './terminal-ipc-host-app.js';
import type {
  TerminalNetworkRouteContextV1,
  TerminalNetworkRouteRegistrationV1,
} from './terminal-route-registry.js';

interface RouteCryptoState {
  metadata: TerminalRouteEnvelopeV1;
  c2dKey: Buffer;
  d2cKey: Buffer;
  nextInbound: bigint;
  nextOutbound: bigint;
}

export interface ConcreteTerminalRouteCodecOptionsV1 {
  terminalId: string;
  localControlPolicyRevision: string;
  identityPrivateKey: string | Buffer | KeyObject;
  now?: () => number;
}

export class ConcreteTerminalRouteEnvelopeCodecV1 implements TerminalRouteEnvelopeCodecV1 {
  private readonly routes = new Map<string, RouteCryptoState>();
  private readonly identityPrivateKey: KeyObject;
  private readonly now: () => number;
  private readonly terminalId: string;
  private readonly localControlPolicyRevision: string;

  constructor(options: ConcreteTerminalRouteCodecOptionsV1) {
    this.identityPrivateKey = options.identityPrivateKey instanceof KeyObject
      ? options.identityPrivateKey
      : createPrivateKey(options.identityPrivateKey);
    if (this.identityPrivateKey.asymmetricKeyType !== 'ed25519') {
      throw new Error('Terminal identity private key must be Ed25519');
    }
    this.terminalId = options.terminalId;
    this.localControlPolicyRevision = options.localControlPolicyRevision;
    this.now = options.now ?? Date.now;
  }

  async decode(envelopeBytes: Uint8Array): Promise<DecodedTerminalRouteEnvelopeV1> {
    const outer = decodeTerminalRouteEnvelopeV1(envelopeBytes);
    if (outer.deviceId !== this.terminalId) throw new Error('TERMINAL_MISMATCH');
    if (outer.kind === TerminalRouteKindV1.attach) return this.establish(outer);
    if (outer.kind === TerminalRouteKindV1.close) {
      return {
        type: 'route_close',
        close: {
          scope: 'route',
          routeSessionId: outer.routeId,
          routeConnectionId: outer.routeConnectionId,
          reasonCode: 'remote_close',
        },
      };
    }
    if (outer.kind !== TerminalRouteKindV1.data) throw new Error('ROUTE_KIND_INVALID');
    const state = this.routes.get(routeKey(outer.routeId, outer.routeConnectionId));
    if (!state) throw new Error('ROUTE_NOT_ACTIVE');
    assertFixedMetadata(state.metadata, outer);
    const encrypted = TerminalRouteCiphertextSchemaV1.parse(
      decodeTerminalRouteJsonV1(outer.opaquePayload),
    );
    if (encrypted.direction !== 'mobile_to_desktop') throw new Error('E2E_DIRECTION_INVALID');
    const sequence = BigInt(encrypted.e2eSequence);
    if (sequence !== state.nextInbound) {
      throw new TerminalRouteCodecRevocationErrorV1({
        scope: 'route',
        routeSessionId: outer.routeId,
        routeConnectionId: outer.routeConnectionId,
        reasonCode: 'e2e_sequence_mismatch',
      }, 'E2E_SEQUENCE_MISMATCH');
    }
    if (BigInt(encrypted.deadlineAtMs) <= BigInt(this.now())) throw new Error('SOURCE_TIMEOUT');
    const plaintext = decrypt(
      state.c2dKey,
      encrypted.ciphertext,
      sequence,
      encrypted.rpcId,
    );
    const request = MobileRequestEnvelopeSchemaV1.parse(JSON.parse(plaintext));
    if (request.id !== encrypted.rpcId) throw new Error('RPC_ID_MISMATCH');
    state.nextInbound++;
    return {
      type: 'rpc_request',
      context: contextFrom(
        state.metadata,
        encrypted,
        this.localControlPolicyRevision,
      ),
      request,
    };
  }

  async encodeResponse(
    response: MobileResponseEnvelopeV1,
    context: TerminalNetworkRouteContextV1,
  ): Promise<Uint8Array> {
    const state = this.requireRoute(context.routeSessionId, context.routeConnectionId);
    const sequence = state.nextOutbound++;
    const ciphertext = encrypt(
      state.d2cKey,
      JSON.stringify(response),
      sequence,
      context.rpcId,
    );
    return encodeTerminalRouteEnvelopeV1({
      ...state.metadata,
      kind: TerminalRouteKindV1.data,
      sequence,
      opaquePayload: encodeTerminalRouteJsonV1({
        v: 1,
        type: 'ciphertext',
        routeId: context.routeSessionId,
        routeConnectionId: context.routeConnectionId,
        mobileClientInstanceId: context.mobileClientInstanceId,
        direction: 'desktop_to_mobile',
        e2eSequence: sequence.toString(),
        rpcId: context.rpcId,
        deadlineAtMs: context.deadlineAtMs,
        ciphertext,
      }),
    });
  }

  async encodeEvent(
    event: MobileEventEnvelopeV1,
    registration: TerminalNetworkRouteRegistrationV1,
  ): Promise<Uint8Array> {
    const state = this.requireRoute(registration.routeSessionId, registration.routeConnectionId);
    const sequence = state.nextOutbound++;
    const ciphertext = encrypt(state.d2cKey, JSON.stringify(event), sequence, event.id);
    return encodeTerminalRouteEnvelopeV1({
      ...state.metadata,
      kind: TerminalRouteKindV1.data,
      sequence,
      opaquePayload: encodeTerminalRouteJsonV1({
        v: 1,
        type: 'ciphertext',
        routeId: registration.routeSessionId,
        routeConnectionId: registration.routeConnectionId,
        mobileClientInstanceId: registration.mobileClientInstanceId,
        direction: 'desktop_to_mobile',
        e2eSequence: sequence.toString(),
        rpcId: event.id,
        deadlineAtMs: registration.routeAuthorizationExpiresAtMs,
        ciphertext,
      }),
    });
  }

  closeRoute(routeSessionId: string, routeConnectionId: string): void {
    this.destroyRoute(routeSessionId, routeConnectionId);
  }

  closeAll(): void {
    for (const state of this.routes.values()) {
      state.c2dKey.fill(0);
      state.d2cKey.fill(0);
    }
    this.routes.clear();
  }

  unprotectAssetSecret(
    routeSessionId: string,
    routeConnectionId: string,
    context: string,
    ciphertext: string,
  ): string {
    const state = this.requireRoute(routeSessionId, routeConnectionId);
    return decrypt(state.c2dKey, ciphertext, 0n, `asset-secret:${context}`);
  }

  protectAssetSecret(
    routeSessionId: string,
    routeConnectionId: string,
    context: string,
    plaintextBase64Url: string,
  ): string {
    const state = this.requireRoute(routeSessionId, routeConnectionId);
    return encrypt(state.d2cKey, plaintextBase64Url, 0n, `asset-secret:${context}`);
  }

  private establish(outer: TerminalRouteEnvelopeV1): DecodedTerminalRouteEnvelopeV1 {
    assertServerMetadata(outer, this.now());
    const hello = TerminalRouteHelloSchemaV1.parse(
      decodeTerminalRouteJsonV1(outer.opaquePayload),
    );
    if (
      hello.routeId !== outer.routeId
      || hello.mobileClientInstanceId !== outer.mobileClientInstanceId
    ) {
      throw new Error('ROUTE_HELLO_MISMATCH');
    }
    const ecdh = createECDH('prime256v1');
    ecdh.generateKeys();
    const mobilePublicKey = Buffer.from(hello.mobilePublicKey, 'base64url');
    const hostPublicKey = ecdh.getPublicKey(undefined, 'uncompressed');
    const hostNonce = randomBytes(32);
    const salt = Buffer.concat([Buffer.from(hello.mobileNonce, 'base64url'), hostNonce]);
    let shared: Buffer | undefined;
    let c2dKey: Buffer | undefined;
    let d2cKey: Buffer | undefined;
    let retained = false;
    try {
      shared = ecdh.computeSecret(mobilePublicKey);
      c2dKey = Buffer.from(hkdfSync(
        'sha256',
        shared,
        salt,
        routeInfo(outer.routeId, outer.routeConnectionId, 'mobile-to-desktop'),
        32,
      ));
      d2cKey = Buffer.from(hkdfSync(
        'sha256',
        shared,
        salt,
        routeInfo(outer.routeId, outer.routeConnectionId, 'desktop-to-mobile'),
        32,
      ));
      const hostPublic = hostPublicKey.toString('base64url');
      const hostNonceText = hostNonce.toString('base64url');
      const transcript = handshakeTranscript(
        outer.deviceId,
        outer.routeId,
        outer.routeConnectionId,
        outer.mobileClientInstanceId,
        hello.mobilePublicKey,
        hello.mobileNonce,
        hostPublic,
        hostNonceText,
      );
      const signature = sign(
        null,
        Buffer.from(transcript, 'utf8'),
        this.identityPrivateKey,
      ).toString('base64url');
      // Construct and encode every fallible public result before replacing
      // the prior route. A failed signature/registration/ACK cannot retain a
      // half-established state or leak newly derived key buffers.
      const registration = registrationFrom(
        outer,
        this.localControlPolicyRevision,
      );
      const responseEnvelope = encodeTerminalRouteEnvelopeV1({
        ...outer,
        kind: TerminalRouteKindV1.ack,
        opaquePayload: encodeTerminalRouteJsonV1({
          v: 1,
          type: 'hello_ack',
          routeId: outer.routeId,
          routeConnectionId: outer.routeConnectionId,
          mobileClientInstanceId: outer.mobileClientInstanceId,
          hostPublicKey: hostPublic,
          hostNonce: hostNonceText,
          signature,
        }),
      });
      const state: RouteCryptoState = {
        metadata: outer,
        c2dKey,
        d2cKey,
        nextInbound: 1n,
        nextOutbound: 1n,
      };
      this.destroyRoute(outer.routeId, outer.routeConnectionId);
      this.routes.set(routeKey(outer.routeId, outer.routeConnectionId), state);
      retained = true;
      return {
        type: 'route_establish',
        registration,
        responseEnvelope,
      };
    } finally {
      shared?.fill(0);
      if (!retained) {
        c2dKey?.fill(0);
        d2cKey?.fill(0);
      }
    }
  }

  private requireRoute(routeId: string, connectionId: string): RouteCryptoState {
    const state = this.routes.get(routeKey(routeId, connectionId));
    if (!state) throw new Error('ROUTE_NOT_ACTIVE');
    return state;
  }

  private destroyRoute(routeId: string, connectionId: string): boolean {
    const key = routeKey(routeId, connectionId);
    const state = this.routes.get(key);
    if (!state) return false;
    state.c2dKey.fill(0);
    state.d2cKey.fill(0);
    return this.routes.delete(key);
  }
}

function registrationFrom(
  outer: TerminalRouteEnvelopeV1,
  localControlPolicyRevision: string,
): TerminalNetworkRouteRegistrationV1 {
  return {
    terminalId: outer.deviceId,
    routeSessionId: outer.routeId,
    routeConnectionId: outer.routeConnectionId,
    mobileClientInstanceId: outer.mobileClientInstanceId,
    desktopBindId: outer.desktopBindId,
    connectionEpoch: outer.connectionEpoch.toString(),
    ownershipRevision: outer.ownershipRevision,
    localControlPolicyRevision,
    authorizationProfile: outer.authorizationProfile as 'read_only' | 'read_write',
    routeAuthorizationExpiresAtMs: outer.authorizationExpiresAtMs.toString(),
    nextMobileE2eSequence: '1',
  };
}

function contextFrom(
  outer: TerminalRouteEnvelopeV1,
  encrypted: {
    e2eSequence: string;
    rpcId: string;
    deadlineAtMs: string;
  },
  localControlPolicyRevision: string,
): TerminalNetworkRouteContextV1 {
  const { nextMobileE2eSequence: _unused, ...fixed } = registrationFrom(
    outer,
    // The codec is the authoritative source for this local-only field; callers
    // replace it from the registered route before dispatch.
    localControlPolicyRevision,
  );
  return {
    ...fixed,
    e2eSequence: encrypted.e2eSequence,
    rpcId: encrypted.rpcId,
    deadlineAtMs: encrypted.deadlineAtMs,
  };
}

function assertServerMetadata(value: TerminalRouteEnvelopeV1, now: number): void {
  if (
    !value.routeId
    || !value.routeConnectionId
    || !value.desktopBindId
    || !value.mobileClientInstanceId
    || value.connectionEpoch < 1n
    || !/^[1-9][0-9]*$/.test(value.ownershipRevision)
    || !/^[1-9][0-9]*$/.test(value.credentialVersion)
    || value.authorizationExpiresAtMs <= BigInt(now)
    || (value.authorizationProfile !== 'read_only'
      && value.authorizationProfile !== 'read_write')
    || value.desktopControlState !== undefined
    || value.authoritativeControlStatus !== undefined
  ) {
    throw new Error('ROUTE_METADATA_INVALID');
  }
}

function assertFixedMetadata(expected: TerminalRouteEnvelopeV1, actual: TerminalRouteEnvelopeV1): void {
  for (const field of [
    'routeId',
    'routeConnectionId',
    'deviceId',
    'desktopBindId',
    'mobileClientInstanceId',
    'ownershipRevision',
    'credentialVersion',
    'authorizationProfile',
  ] as const) {
    if (expected[field] !== actual[field]) throw new Error('ROUTE_FENCE_MISMATCH');
  }
  if (
    expected.connectionEpoch !== actual.connectionEpoch
    || expected.authorizationExpiresAtMs !== actual.authorizationExpiresAtMs
    || expected.desktopControlState !== undefined
    || actual.desktopControlState !== undefined
    || expected.authoritativeControlStatus !== undefined
    || actual.authoritativeControlStatus !== undefined
  ) {
    throw new Error('ROUTE_FENCE_MISMATCH');
  }
}

function routeKey(routeId: string, connectionId: string): string {
  return `${routeId}\0${connectionId}`;
}

function routeInfo(routeId: string, connectionId: string, direction: string): string {
  return `mobilecodex-terminal-control/v1/${routeId}/${connectionId}/${direction}`;
}

function handshakeTranscript(
  deviceId: string,
  routeId: string,
  routeConnectionId: string,
  mobileClientInstanceId: string,
  mobilePublicKey: string,
  mobileNonce: string,
  hostPublicKey: string,
  hostNonce: string,
): string {
  return [
    'mobilecodex-terminal-route-handshake-v1',
    deviceId,
    routeId,
    routeConnectionId,
    mobileClientInstanceId,
    mobilePublicKey,
    mobileNonce,
    hostPublicKey,
    hostNonce,
  ].join('\n');
}

function aad(sequence: bigint, rpcId: string): Buffer {
  return Buffer.from(`${sequence.toString()}|${rpcId}`, 'utf8');
}

function encrypt(key: Buffer, plaintext: string, sequence: bigint, rpcId: string): string {
  const iv = randomBytes(12);
  const cipher = createCipheriv('aes-256-gcm', key, iv);
  cipher.setAAD(aad(sequence, rpcId));
  const body = Buffer.concat([cipher.update(plaintext, 'utf8'), cipher.final()]);
  return Buffer.concat([iv, body, cipher.getAuthTag()]).toString('base64url');
}

function decrypt(key: Buffer, payload: string, sequence: bigint, rpcId: string): string {
  const combined = Buffer.from(payload, 'base64url');
  if (combined.length < 29) throw new Error('E2E_CIPHERTEXT_INVALID');
  const iv = combined.subarray(0, 12);
  const tag = combined.subarray(combined.length - 16);
  const body = combined.subarray(12, combined.length - 16);
  const decipher = createDecipheriv('aes-256-gcm', key, iv);
  decipher.setAAD(aad(sequence, rpcId));
  decipher.setAuthTag(tag);
  return Buffer.concat([decipher.update(body), decipher.final()]).toString('utf8');
}
