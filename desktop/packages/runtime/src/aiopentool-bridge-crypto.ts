import { createCipheriv, createDecipheriv } from "node:crypto";
import { chacha20poly1305 } from "@noble/ciphers/chacha";

export type AiOpenToolBridgeCryptoBackend = "native" | "portable";

const CHACHA20_POLY1305_KEY_BYTES = 32;
const CHACHA20_POLY1305_NONCE_BYTES = 12;
const CHACHA20_POLY1305_TAG_BYTES = 16;

let cachedNativeChaCha20Poly1305Support: boolean | undefined;

export function aiOpenToolBridgeCryptoBackend(
  nativeSupported = supportsNativeChaCha20Poly1305(),
): AiOpenToolBridgeCryptoBackend {
  return nativeSupported ? "native" : "portable";
}

export function sealAiOpenToolBridgePayload(
  key: Uint8Array,
  nonce: Uint8Array,
  plain: Uint8Array,
  associatedData: Uint8Array,
  backend = aiOpenToolBridgeCryptoBackend(),
): Buffer {
  validateInputs(key, nonce);
  if (backend === "portable") {
    return Buffer.from(chacha20poly1305(key, nonce, associatedData).encrypt(plain));
  }
  const cipher = createCipheriv("chacha20-poly1305", key, nonce, { authTagLength: CHACHA20_POLY1305_TAG_BYTES });
  cipher.setAAD(associatedData, { plaintextLength: plain.length });
  return Buffer.concat([cipher.update(plain), cipher.final(), cipher.getAuthTag()]);
}

export function openAiOpenToolBridgePayload(
  key: Uint8Array,
  nonce: Uint8Array,
  ciphertextAndTag: Uint8Array,
  associatedData: Uint8Array,
  backend = aiOpenToolBridgeCryptoBackend(),
): Buffer {
  validateInputs(key, nonce);
  if (ciphertextAndTag.length < CHACHA20_POLY1305_TAG_BYTES) {
    throw new Error("AiOpenTool bridge ciphertext is shorter than its authentication tag.");
  }
  if (backend === "portable") {
    return Buffer.from(chacha20poly1305(key, nonce, associatedData).decrypt(ciphertextAndTag));
  }
  const body = ciphertextAndTag.subarray(0, -CHACHA20_POLY1305_TAG_BYTES);
  const tag = ciphertextAndTag.subarray(-CHACHA20_POLY1305_TAG_BYTES);
  const decipher = createDecipheriv("chacha20-poly1305", key, nonce, { authTagLength: CHACHA20_POLY1305_TAG_BYTES });
  decipher.setAAD(associatedData, { plaintextLength: body.length });
  decipher.setAuthTag(tag);
  return Buffer.concat([decipher.update(body), decipher.final()]);
}

function supportsNativeChaCha20Poly1305(): boolean {
  if (cachedNativeChaCha20Poly1305Support !== undefined) {
    return cachedNativeChaCha20Poly1305Support;
  }
  try {
    const key = Buffer.alloc(CHACHA20_POLY1305_KEY_BYTES);
    const nonce = Buffer.alloc(CHACHA20_POLY1305_NONCE_BYTES);
    const cipher = createCipheriv("chacha20-poly1305", key, nonce, { authTagLength: CHACHA20_POLY1305_TAG_BYTES });
    cipher.setAAD(Buffer.alloc(0), { plaintextLength: 0 });
    cipher.final();
    cachedNativeChaCha20Poly1305Support = cipher.getAuthTag().length === CHACHA20_POLY1305_TAG_BYTES;
  } catch {
    cachedNativeChaCha20Poly1305Support = false;
  }
  return cachedNativeChaCha20Poly1305Support;
}

function validateInputs(key: Uint8Array, nonce: Uint8Array): void {
  if (key.length !== CHACHA20_POLY1305_KEY_BYTES) {
    throw new Error(`AiOpenTool bridge key must be ${CHACHA20_POLY1305_KEY_BYTES} bytes.`);
  }
  if (nonce.length !== CHACHA20_POLY1305_NONCE_BYTES) {
    throw new Error(`AiOpenTool bridge nonce must be ${CHACHA20_POLY1305_NONCE_BYTES} bytes.`);
  }
}
