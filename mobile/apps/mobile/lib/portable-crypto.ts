import { p256 } from '@noble/curves/p256';
import { hkdf } from '@noble/hashes/hkdf';
import { sha256 } from '@noble/hashes/sha256';
import { utf8ToBytes } from '@noble/hashes/utils';
import { gcm } from '@noble/ciphers/aes';
import { base64UrlToBytes, bytesToBase64Url } from '@codex-mobile/crypto';

export function portableRandomBytes(length: number): Uint8Array {
  const webCrypto = globalThis.crypto as Crypto | undefined;
  if (webCrypto?.getRandomValues) {
    return webCrypto.getRandomValues(new Uint8Array(length));
  }
  throw new Error('安全随机数不可用，请重新启动应用');
}

/**
 * React Native/Hermes 目前不保证提供全局 TextDecoder。
 * 这里使用纯 JavaScript 解码 UTF-8，避免解密成功后在字符串转换阶段失败。
 */
export function portableBytesToUtf8(bytes: Uint8Array): string {
  let result = '';
  let index = 0;

  while (index < bytes.length) {
    const first = bytes[index++];
    let codePoint: number;
    let continuationCount: number;

    if (first <= 0x7f) {
      codePoint = first;
      continuationCount = 0;
    } else if (first >= 0xc2 && first <= 0xdf) {
      codePoint = first & 0x1f;
      continuationCount = 1;
    } else if (first >= 0xe0 && first <= 0xef) {
      codePoint = first & 0x0f;
      continuationCount = 2;
    } else if (first >= 0xf0 && first <= 0xf4) {
      codePoint = first & 0x07;
      continuationCount = 3;
    } else {
      throw new Error('UTF-8 数据格式无效');
    }

    if (index + continuationCount > bytes.length) {
      throw new Error('UTF-8 数据不完整');
    }

    for (let offset = 0; offset < continuationCount; offset++) {
      const next = bytes[index++];
      if ((next & 0xc0) !== 0x80) throw new Error('UTF-8 连续字节无效');
      codePoint = (codePoint << 6) | (next & 0x3f);
    }

    if (
      (continuationCount === 1 && codePoint < 0x80)
      || (continuationCount === 2 && codePoint < 0x800)
      || (continuationCount === 3 && codePoint < 0x10000)
      || (codePoint >= 0xd800 && codePoint <= 0xdfff)
      || codePoint > 0x10ffff
    ) {
      throw new Error('UTF-8 编码不是最短或有效形式');
    }

    result += String.fromCodePoint(codePoint);
  }

  return result;
}

export interface PortableKeyPair {
  privateKey: Uint8Array;
  publicKey: Uint8Array;
}

export function generatePortableKeyPair(): PortableKeyPair {
  let privateKey = portableRandomBytes(32);
  while (!p256.utils.isValidPrivateKey(privateKey)) privateKey = portableRandomBytes(32);
  return {
    privateKey,
    publicKey: p256.getPublicKey(privateKey, false),
  };
}

export function derivePortableSessionKey(
  privateKey: Uint8Array,
  publicKey: Uint8Array,
  salt: Uint8Array,
  info: string,
): Uint8Array {
  if (privateKey.length !== 32) throw new Error('手机私钥格式无效，请重新配对');
  if (publicKey.length !== 65 || publicKey[0] !== 0x04) throw new Error('主机公钥格式无效');
  const sharedPoint = p256.getSharedSecret(privateKey, publicKey, false);
  // WebCrypto ECDH deriveBits(P-256, 256) 返回共享点的 x 坐标。
  const sharedX = sharedPoint.slice(1, 33);
  return hkdf(sha256, sharedX, salt, utf8ToBytes(info), 32);
}

export class PortableSessionCipher {
  constructor(private readonly sessionKey: Uint8Array) {
    if (sessionKey.length !== 32) throw new Error('AES-GCM 会话密钥必须为 32 字节');
  }

  async encrypt(plaintext: string, seq: number, id: string): Promise<string> {
    const iv = portableRandomBytes(12);
    const aad = utf8ToBytes(`${seq}|${id}`);
    const encrypted = gcm(this.sessionKey, iv, aad).encrypt(utf8ToBytes(plaintext));
    const combined = new Uint8Array(iv.length + encrypted.length);
    combined.set(iv, 0);
    combined.set(encrypted, iv.length);
    return bytesToBase64Url(combined);
  }

  async decrypt(payload: string, seq: number, id: string): Promise<string> {
    const combined = base64UrlToBytes(payload);
    if (combined.length < 28) throw new Error('密文长度无效');
    const iv = combined.slice(0, 12);
    const encrypted = combined.slice(12);
    const aad = utf8ToBytes(`${seq}|${id}`);
    return portableBytesToUtf8(gcm(this.sessionKey, iv, aad).decrypt(encrypted));
  }
}
