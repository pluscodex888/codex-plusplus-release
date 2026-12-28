/**
 * 会话加密器：封装 AES-GCM 加密/解密 + 序列号管理
 *
 * 密文格式：base64url(iv(12) | ciphertext_with_tag)
 * AAD = `${seq}|${id}` 的 UTF-8 编码
 */

import { encrypt as aesGcmEncrypt, decrypt as aesGcmDecrypt } from './aes-gcm.js';
import { bytesToBase64Url, base64UrlToBytes } from './base64url.js';

const IV_LENGTH = 12;

/**
 * 会话加密器，封装加密/解密逻辑与 AAD 构造。
 *
 * 用法：
 * ```typescript
 * const cipher = new SessionCipher(sessionKey);
 * const encrypted = await cipher.encrypt("hello", 1, "msg-001");
 * const decrypted = await cipher.decrypt(encrypted, 1, "msg-001");
 * ```
 */
export class SessionCipher {
  /** 会话密钥（AES-GCM 256） */
  private readonly sessionKey: CryptoKey;

  constructor(sessionKey: CryptoKey) {
    this.sessionKey = sessionKey;
  }

  /**
   * 加密明文。
   *
   * @param plaintext - 明文字符串
   * @param seq - 序列号（单调递增）
   * @param id - 消息 ID（用于防止混淆）
   * @returns base64url(iv | ciphertext_with_tag)
   */
  async encrypt(plaintext: string, seq: number, id: string): Promise<string> {
    const encoder = new TextEncoder();
    const plaintextBytes = encoder.encode(plaintext);
    const aad = encoder.encode(`${seq}|${id}`);

    const { ciphertext, iv } = await aesGcmEncrypt(
      this.sessionKey,
      plaintextBytes,
      aad,
    );

    // 组合 iv + ciphertext（含 tag）
    const combined = new Uint8Array(iv.length + ciphertext.length);
    combined.set(iv, 0);
    combined.set(ciphertext, iv.length);

    return bytesToBase64Url(combined);
  }

  /**
   * 解密密文。
   *
   * @param envelopePayload - base64url(iv | ciphertext_with_tag)
   * @param seq - 序列号（必须与加密时一致）
   * @param id - 消息 ID（必须与加密时一致）
   * @returns 解密后的明文字符串
   * @throws 如果 seq 或 id 不匹配（AAD 认证失败）
   */
  async decrypt(envelopePayload: string, seq: number, id: string): Promise<string> {
    const combined = base64UrlToBytes(envelopePayload);

    if (combined.length < IV_LENGTH + 16) {
      throw new Error(
        `Invalid envelope: too short (${combined.length} bytes, need at least ${IV_LENGTH + 16})`,
      );
    }

    const iv = combined.slice(0, IV_LENGTH);
    const ciphertext = combined.slice(IV_LENGTH);

    const encoder = new TextEncoder();
    const aad = encoder.encode(`${seq}|${id}`);

    const plaintext = await aesGcmDecrypt(this.sessionKey, ciphertext, iv, aad);

    const decoder = new TextDecoder();
    return decoder.decode(plaintext);
  }
}

/**
 * 创建会话加密器的便捷工厂函数。
 *
 * @param sessionKey - AES-GCM 256 会话密钥
 * @returns SessionCipher 实例
 */
export function createSessionCipher(sessionKey: CryptoKey): SessionCipher {
  return new SessionCipher(sessionKey);
}
