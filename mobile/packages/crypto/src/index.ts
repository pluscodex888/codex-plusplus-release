/**
 * @codex-mobile/crypto - 协议级加密包
 *
 * 跨平台（Node 20 / Cloudflare Worker / React Native），
 * 底层使用 Web Crypto API（globalThis.crypto.subtle）。
 *
 * React Native 环境自动检测 WebCrypto 可用性，
 * 若不可用则通过 expo polyfill 层提示安装 expo-crypto。
 */

// 导出所有公共 API
export {
  bytesToBase64Url,
  base64UrlToBytes,
  bytesToHex,
  hexToBytes,
} from './base64url.js';

export {
  generateKeyPair,
  exportPublicKeyRaw,
  importPublicKeyRaw,
  importEcdhPrivateKey,
  exportEcdhPrivateKey,
} from './keys.js';

export {
  deriveSharedBits,
  deriveSessionKey,
} from './ecdh.js';

export {
  encrypt as aesGcmEncrypt,
  decrypt as aesGcmDecrypt,
  encryptWithFixedIv,
} from './aes-gcm.js';

export {
  SessionCipher,
  createSessionCipher,
} from './session.js';

export {
  generatePairingCode,
  verifyPairingCode,
  derivePairingKey,
} from './pairing-code.js';

export {
  SeqReplayGuard,
  type SeqCheckResult,
} from './seq-guard.js';

// Expo / RN 适配层也从主入口导出（便于自动检测）
export {
  isWebCryptoAvailable,
  ensureCrypto,
  isReactNative,
} from './expo.js';
