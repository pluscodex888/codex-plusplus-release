/**
 * ECDH P-256 密钥对生成与导入导出
 *
 * 使用 Web Crypto API（globalThis.crypto.subtle）。
 * 公钥以 65 字节未压缩点格式（0x04 + x(32) + y(32)）表示。
 */

/** Uint8Array → BufferSource（TS 5.7+ 类型兼容） */
function toBs(bytes: Uint8Array): BufferSource {
  return bytes as unknown as BufferSource;
}

const ECDH_PARAMS: EcKeyGenParams = {
  name: 'ECDH',
  namedCurve: 'P-256',
};

/**
 * 生成 ECDH P-256 密钥对。
 * 返回 CryptoKey 句柄 + 65 字节未压缩点格式的原始公钥。
 *
 * @returns 包含 publicKey、privateKey、publicKeyRaw 的对象
 */
export async function generateKeyPair(): Promise<{
  publicKey: CryptoKey;
  privateKey: CryptoKey;
  publicKeyRaw: Uint8Array;
}> {
  const { publicKey, privateKey } = await crypto.subtle.generateKey(
    ECDH_PARAMS,
    true,
    ['deriveBits', 'deriveKey'],
  );
  const publicKeyRaw = await exportPublicKeyRaw(publicKey);
  return { publicKey, privateKey, publicKeyRaw };
}

/**
 * 将 ECDH 公钥导出为 65 字节未压缩点格式（0x04 + x(32) + y(32)）。
 *
 * @param key - CryptoKey 公钥
 * @returns 65 字节的 Uint8Array
 */
export async function exportPublicKeyRaw(key: CryptoKey): Promise<Uint8Array> {
  const raw = await crypto.subtle.exportKey('raw', key);
  return new Uint8Array(raw);
}

/**
 * 从 65 字节未压缩点格式导入 ECDH 公钥。
 *
 * @param bytes - 65 字节的 Uint8Array，首字节必须为 0x04
 * @returns CryptoKey 公钥
 * @throws 如果输入长度或格式不正确
 */
export async function importPublicKeyRaw(bytes: Uint8Array): Promise<CryptoKey> {
  if (bytes.length !== 65) {
    throw new Error(
      `Invalid public key: expected 65 bytes, got ${bytes.length}`,
    );
  }
  if (bytes[0] !== 0x04) {
    throw new Error(
      `Invalid public key: expected uncompressed prefix 0x04, got 0x${bytes[0].toString(16)}`,
    );
  }
  return crypto.subtle.importKey('raw', toBs(bytes), ECDH_PARAMS, true, []);
}

/**
 * 从 PKCS#8 DER 编码字节导入 ECDH 私钥（用于持久化恢复）。
 *
 * @param pkcs8 - PKCS#8 编码的私钥字节
 * @returns CryptoKey 私钥，可用于 deriveBits / deriveKey
 */
export async function importEcdhPrivateKey(pkcs8: Uint8Array): Promise<CryptoKey> {
  return crypto.subtle.importKey(
    'pkcs8',
    toBs(pkcs8),
    ECDH_PARAMS,
    true,
    ['deriveBits', 'deriveKey'],
  );
}

/**
 * 将 ECDH 私钥导出为 PKCS#8 DER 编码字节（用于持久化）。
 *
 * @param key - CryptoKey 私钥
 * @returns PKCS#8 编码的 Uint8Array
 */
export async function exportEcdhPrivateKey(key: CryptoKey): Promise<Uint8Array> {
  const pkcs8 = await crypto.subtle.exportKey('pkcs8', key);
  return new Uint8Array(pkcs8);
}
