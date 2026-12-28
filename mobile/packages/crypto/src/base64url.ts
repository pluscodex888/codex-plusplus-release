/**
 * Base64url 编解码 + 十六进制工具
 *
 * 纯 JavaScript 实现，不依赖 Node.js Buffer / btoa / atob，
 * 可在 Node 20 / Cloudflare Worker / React Native 三种环境运行。
 */

const BASE64URL_ALPHABET =
  'ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_';

const BASE64URL_REVERSE: Record<string, number> = (() => {
  const map: Record<string, number> = {};
  for (let i = 0; i < BASE64URL_ALPHABET.length; i++) {
    map[BASE64URL_ALPHABET[i]] = i;
  }
  return map;
})();

/**
 * 将 Uint8Array 编码为 base64url 字符串（无 = 填充）。
 *
 * @param bytes - 待编码的字节数组
 * @returns base64url 编码字符串
 */
export function bytesToBase64Url(bytes: Uint8Array): string {
  let out = '';
  const len = bytes.length;
  let i = 0;

  while (i < len) {
    const remaining = len - i;

    if (remaining >= 3) {
      const b1 = bytes[i];
      const b2 = bytes[i + 1];
      const b3 = bytes[i + 2];
      out += BASE64URL_ALPHABET[b1 >> 2];
      out += BASE64URL_ALPHABET[((b1 & 0x03) << 4) | (b2 >> 4)];
      out += BASE64URL_ALPHABET[((b2 & 0x0f) << 2) | (b3 >> 6)];
      out += BASE64URL_ALPHABET[b3 & 0x3f];
      i += 3;
    } else if (remaining === 2) {
      const b1 = bytes[i];
      const b2 = bytes[i + 1];
      out += BASE64URL_ALPHABET[b1 >> 2];
      out += BASE64URL_ALPHABET[((b1 & 0x03) << 4) | (b2 >> 4)];
      out += BASE64URL_ALPHABET[(b2 & 0x0f) << 2];
      i += 2;
    } else {
      const b1 = bytes[i];
      out += BASE64URL_ALPHABET[b1 >> 2];
      out += BASE64URL_ALPHABET[(b1 & 0x03) << 4];
      i += 1;
    }
  }

  return out;
}

/**
 * 将 base64url 字符串解码为 Uint8Array。
 * 兼容带 / 不带 = 填充的输入，也兼容标准 base64（+ / → - _）。
 *
 * @param s - base64url 编码字符串
 * @returns 解码后的字节数组
 * @throws 如果输入包含非法字符或长度不合法
 */
export function base64UrlToBytes(s: string): Uint8Array {
  const cleaned = s.replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '');
  const len = cleaned.length;

  if (len % 4 === 1) {
    throw new Error('Invalid base64url string: length % 4 === 1');
  }

  const fullGroups = Math.floor(len / 4);
  const remainder = len % 4;
  let outputLen = fullGroups * 3;
  if (remainder === 2) outputLen += 1;
  else if (remainder === 3) outputLen += 2;

  const output = new Uint8Array(outputLen);
  let outIdx = 0;
  let i = 0;

  while (i + 4 <= len) {
    const c1 = BASE64URL_REVERSE[cleaned[i]];
    const c2 = BASE64URL_REVERSE[cleaned[i + 1]];
    const c3 = BASE64URL_REVERSE[cleaned[i + 2]];
    const c4 = BASE64URL_REVERSE[cleaned[i + 3]];

    if (c1 === undefined || c2 === undefined || c3 === undefined || c4 === undefined) {
      throw new Error('Invalid base64url character');
    }

    output[outIdx++] = (c1 << 2) | (c2 >> 4);
    output[outIdx++] = ((c2 & 0x0f) << 4) | (c3 >> 2);
    output[outIdx++] = ((c3 & 0x03) << 6) | c4;
    i += 4;
  }

  if (remainder === 2) {
    const c1 = BASE64URL_REVERSE[cleaned[i]];
    const c2 = BASE64URL_REVERSE[cleaned[i + 1]];
    if (c1 === undefined || c2 === undefined) {
      throw new Error('Invalid base64url character');
    }
    output[outIdx++] = (c1 << 2) | (c2 >> 4);
  } else if (remainder === 3) {
    const c1 = BASE64URL_REVERSE[cleaned[i]];
    const c2 = BASE64URL_REVERSE[cleaned[i + 1]];
    const c3 = BASE64URL_REVERSE[cleaned[i + 2]];
    if (c1 === undefined || c2 === undefined || c3 === undefined) {
      throw new Error('Invalid base64url character');
    }
    output[outIdx++] = (c1 << 2) | (c2 >> 4);
    output[outIdx++] = ((c2 & 0x0f) << 4) | (c3 >> 2);
  }

  return output;
}

/**
 * 将 Uint8Array 编码为十六进制字符串（小写）。
 *
 * @param bytes - 待编码的字节数组
 * @returns 十六进制字符串
 */
export function bytesToHex(bytes: Uint8Array): string {
  let out = '';
  for (let i = 0; i < bytes.length; i++) {
    out += bytes[i].toString(16).padStart(2, '0');
  }
  return out;
}

/**
 * 将十六进制字符串解码为 Uint8Array。
 *
 * @param hex - 十六进制字符串（长度必须为偶数）
 * @returns 解码后的字节数组
 * @throws 如果输入长度不是偶数或包含非法字符
 */
export function hexToBytes(hex: string): Uint8Array {
  if (hex.length % 2 !== 0) {
    throw new Error('Invalid hex string: length must be even');
  }
  const out = new Uint8Array(hex.length / 2);
  for (let i = 0; i < hex.length; i += 2) {
    const byte = parseInt(hex.slice(i, i + 2), 16);
    if (Number.isNaN(byte)) {
      throw new Error('Invalid hex string: non-hex character');
    }
    out[i / 2] = byte;
  }
  return out;
}
