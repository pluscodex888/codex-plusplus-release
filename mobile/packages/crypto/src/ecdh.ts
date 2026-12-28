/**
 * ECDH 密钥协商 + HKDF-SHA256 会话密钥派生
 *
 * 使用 Web Crypto API 实现：
 * - deriveBits：ECDH P-256 → 32 字节共享密钥
 * - deriveKey：HKDF-SHA256 → AES-GCM 256 会话密钥
 */

/** Uint8Array → BufferSource（TS 5.7+ 类型兼容） */
function toBs(bytes: Uint8Array): BufferSource {
  return bytes as unknown as BufferSource;
}

/** ArrayBuffer → BufferSource（直接传递，ArrayBuffer 本身即为 BufferSource） */

/**
 * 通过 ECDH 派生共享密钥位（32 字节）。
 *
 * @param privateKey - 本方 ECDH 私钥
 * @param publicKey - 对方 ECDH 公钥
 * @returns 32 字节共享密钥
 */
export async function deriveSharedBits(
  privateKey: CryptoKey,
  publicKey: CryptoKey,
): Promise<Uint8Array> {
  const bits = await crypto.subtle.deriveBits(
    { name: 'ECDH', public: publicKey },
    privateKey,
    256,
  );
  return new Uint8Array(bits);
}

/**
 * 通过 ECDH + HKDF-SHA256 派生 AES-GCM 256 会话密钥。
 *
 * 流程：
 * 1. ECDH deriveBits → 32 字节共享密钥
 * 2. importKey 为 HKDF 基密钥
 * 3. HKDF deriveKey → AES-GCM 256
 *
 * @param privateKey - 本方 ECDH 私钥
 * @param publicKey - 对方 ECDH 公钥
 * @param salt - HKDF 盐值
 * @param info - HKDF info 上下文（字符串，UTF-8 编码）
 * @returns AES-GCM 256 CryptoKey（不可导出）
 */
export async function deriveSessionKey(
  privateKey: CryptoKey,
  publicKey: CryptoKey,
  salt: Uint8Array,
  info: string,
): Promise<CryptoKey> {
  // Step 1: ECDH 派生共享密钥
  const sharedBits = await crypto.subtle.deriveBits(
    { name: 'ECDH', public: publicKey },
    privateKey,
    256,
  );

  // Step 2: 导入为 HKDF 基密钥
  const baseKey = await crypto.subtle.importKey(
    'raw',
    sharedBits,
    { name: 'HKDF' },
    false,
    ['deriveKey', 'deriveBits'],
  );

  // Step 3: HKDF 派生 AES-GCM 256 会话密钥
  const encoder = new TextEncoder();
  const infoBytes = encoder.encode(info);

  return crypto.subtle.deriveKey(
    { name: 'HKDF', hash: 'SHA-256', salt: toBs(salt), info: toBs(infoBytes) },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}
