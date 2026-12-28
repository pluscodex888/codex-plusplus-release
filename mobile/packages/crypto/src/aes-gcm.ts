/**
 * AES-GCM 256 加密 / 解密
 *
 * - IV 长度 12 字节，每次加密随机生成
 * - 认证标签 128 位（Web Crypto 默认）
 * - 支持 AAD（附加认证数据）
 */

const IV_LENGTH = 12;

/**
 * 将 Uint8Array 转换为 Web Crypto API 所需的 BufferSource。
 * TypeScript 5.7+ 中 Uint8Array 默认为 Uint8Array<ArrayBufferLike>，
 * 而 Web Crypto 期望 BufferSource（ArrayBuffer 后端）。
 * 运行时所有 Uint8Array 实例均为 ArrayBuffer 后端。
 */
function toBs(bytes: Uint8Array): BufferSource {
  return bytes as unknown as BufferSource;
}

/**
 * 使用 AES-GCM 加密明文。
 *
 * @param key - AES-GCM 256 CryptoKey
 * @param plaintext - 待加密的明文字节
 * @param aad - 附加认证数据（不被加密，但参与认证）
 * @returns 包含 ciphertext（含 tag）和 iv 的对象
 */
export async function encrypt(
  key: CryptoKey,
  plaintext: Uint8Array,
  aad: Uint8Array,
): Promise<{ ciphertext: Uint8Array; iv: Uint8Array }> {
  const iv = crypto.getRandomValues(new Uint8Array(IV_LENGTH));
  const buffer = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: toBs(iv), additionalData: toBs(aad), tagLength: 128 },
    key,
    toBs(plaintext),
  );
  return { ciphertext: new Uint8Array(buffer), iv };
}

/**
 * 使用 AES-GCM 解密密文。
 *
 * @param key - AES-GCM 256 CryptoKey
 * @param ciphertext - 密文（含 16 字节 tag，由 encrypt 返回）
 * @param iv - 加密时使用的 12 字节 IV
 * @param aad - 加密时使用的附加认证数据
 * @returns 解密后的明文字节
 * @throws 如果密文或 AAD 被篡改（认证失败）
 */
export async function decrypt(
  key: CryptoKey,
  ciphertext: Uint8Array,
  iv: Uint8Array,
  aad: Uint8Array,
): Promise<Uint8Array> {
  const buffer = await crypto.subtle.decrypt(
    { name: 'AES-GCM', iv: toBs(iv), additionalData: toBs(aad), tagLength: 128 },
    key,
    toBs(ciphertext),
  );
  return new Uint8Array(buffer);
}

/**
 * 使用固定 IV 加密（仅用于测试向量 / 跨平台一致性验证）。
 * 生产环境请使用 encrypt()（随机 IV）。
 *
 * @param key - AES-GCM 256 CryptoKey
 * @param plaintext - 待加密的明文字节
 * @param aad - 附加认证数据
 * @param iv - 固定的 12 字节 IV
 * @returns 包含 ciphertext（含 tag）和 iv 的对象
 */
export async function encryptWithFixedIv(
  key: CryptoKey,
  plaintext: Uint8Array,
  aad: Uint8Array,
  iv: Uint8Array,
): Promise<{ ciphertext: Uint8Array; iv: Uint8Array }> {
  if (iv.length !== IV_LENGTH) {
    throw new Error(`IV must be ${IV_LENGTH} bytes, got ${iv.length}`);
  }
  const buffer = await crypto.subtle.encrypt(
    { name: 'AES-GCM', iv: toBs(iv), additionalData: toBs(aad), tagLength: 128 },
    key,
    toBs(plaintext),
  );
  return { ciphertext: new Uint8Array(buffer), iv };
}
