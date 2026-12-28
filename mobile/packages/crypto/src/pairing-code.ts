/**
 * 配对码生成与验证
 *
 * - 6 位数字配对码，使用 crypto.getRandomValues 生成
 * - 常量时间比较，防止时序攻击
 * - HKDF 派生配对密钥
 */

/** Uint8Array → BufferSource（TS 5.7+ 类型兼容） */
function toBs(bytes: Uint8Array): BufferSource {
  return bytes as unknown as BufferSource;
}

/**
 * 生成 6 位数字配对码（000000-999999）。
 *
 * 使用 crypto.getRandomValues 确保随机性。
 *
 * @returns 6 位数字字符串
 */
export function generatePairingCode(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(6));
  let code = '';
  for (let i = 0; i < 6; i++) {
    code += (bytes[i] % 10).toString();
  }
  return code;
}

/**
 * 常量时间比较配对码，防止时序攻击。
 *
 * @param input - 用户输入的配对码
 * @param expected - 期望的配对码
 * @returns 是否匹配
 */
export function verifyPairingCode(input: string, expected: string): boolean {
  if (input.length !== expected.length) {
    return false;
  }

  let result = 0;
  for (let i = 0; i < input.length; i++) {
    result |= input.charCodeAt(i) ^ expected.charCodeAt(i);
  }

  return result === 0;
}

/**
 * 从配对码派生 AES-GCM 256 密钥（用于配对阶段加密 mobilePub）。
 *
 * 使用 HKDF-SHA256，info = "pairing-v1"，salt = hostId。
 *
 * @param code - 6 位配对码
 * @param hostId - Host ID（作为 HKDF salt）
 * @returns AES-GCM 256 CryptoKey
 */
export async function derivePairingKey(
  code: string,
  hostId: string,
): Promise<CryptoKey> {
  const encoder = new TextEncoder();
  const codeBytes = encoder.encode(code);
  const salt = encoder.encode(hostId);
  const info = encoder.encode('pairing-v1');

  const baseKey = await crypto.subtle.importKey(
    'raw',
    toBs(codeBytes),
    { name: 'HKDF' },
    false,
    ['deriveKey', 'deriveBits'],
  );

  return crypto.subtle.deriveKey(
    { name: 'HKDF', hash: 'SHA-256', salt: toBs(salt), info: toBs(info) },
    baseKey,
    { name: 'AES-GCM', length: 256 },
    false,
    ['encrypt', 'decrypt'],
  );
}
