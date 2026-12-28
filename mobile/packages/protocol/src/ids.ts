import { customAlphabet } from "nanoid";

// base64url 字母表（RFC 4648 Section 5，无 padding）
const B64URL_CHARS = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_";

// 反向查找表：字符 -> 6 位数值
const B64URL_DECODE: Record<string, number> = (() => {
  const map: Record<string, number> = {};
  for (let i = 0; i < B64URL_CHARS.length; i++) {
    map[B64URL_CHARS[i]] = i;
  }
  return map;
})();

// base64url 校验正则：仅含字母表字符，无 padding
const B64URL_REGEX = /^[A-Za-z0-9_-]*$/;

// 32 位十六进制随机字符串生成器（用 nanoid 自定义字母表，避免依赖 Node crypto）
const hex32 = customAlphabet("0123456789abcdef", 32);

/**
 * 校验字符串是否为合法的 base64url 编码（允许空串）。
 * @param value 待校验字符串
 * @returns 合法返回 true
 */
export function isBase64Url(value: string): boolean {
  return typeof value === "string" && B64URL_REGEX.test(value);
}

/**
 * 将字节数组编码为 base64url 字符串（无 padding）。
 * 纯 JS 实现，兼容 Node 20 / Cloudflare Worker / React Native。
 * @param bytes 输入字节
 * @returns base64url 字符串
 */
export function bytesToBase64Url(bytes: Uint8Array): string {
  let out = "";
  let i = 0;
  const len = bytes.length;
  for (; i + 2 < len; i += 3) {
    const b0 = bytes[i];
    const b1 = bytes[i + 1];
    const b2 = bytes[i + 2];
    out += B64URL_CHARS[b0 >> 2];
    out += B64URL_CHARS[((b0 & 0x03) << 4) | (b1 >> 4)];
    out += B64URL_CHARS[((b1 & 0x0f) << 2) | (b2 >> 6)];
    out += B64URL_CHARS[b2 & 0x3f];
  }
  if (i < len) {
    const b0 = bytes[i];
    out += B64URL_CHARS[b0 >> 2];
    if (i + 1 < len) {
      const b1 = bytes[i + 1];
      out += B64URL_CHARS[((b0 & 0x03) << 4) | (b1 >> 4)];
      out += B64URL_CHARS[(b1 & 0x0f) << 2];
    } else {
      out += B64URL_CHARS[(b0 & 0x03) << 4];
    }
  }
  return out;
}

/**
 * 将 base64url 字符串解码为字节数组。
 * @param input base64url 字符串
 * @returns 解码后的字节
 */
export function base64UrlToBytes(input: string): Uint8Array {
  if (!isBase64Url(input)) {
    throw new Error("invalid base64url string");
  }
  const len = input.length;
  const out: number[] = [];
  let i = 0;
  for (; i + 3 < len; i += 4) {
    const c0 = B64URL_DECODE[input[i]];
    const c1 = B64URL_DECODE[input[i + 1]];
    const c2 = B64URL_DECODE[input[i + 2]];
    const c3 = B64URL_DECODE[input[i + 3]];
    out.push((c0 << 2) | (c1 >> 4));
    out.push(((c1 & 0x0f) << 4) | (c2 >> 2));
    out.push(((c2 & 0x03) << 6) | c3);
  }
  if (i < len) {
    const c0 = B64URL_DECODE[input[i]];
    const c1 = B64URL_DECODE[input[i + 1]];
    out.push((c0 << 2) | (c1 >> 4));
    if (i + 2 < len) {
      const c2 = B64URL_DECODE[input[i + 2]];
      out.push(((c1 & 0x0f) << 4) | (c2 >> 2));
    }
  }
  return new Uint8Array(out);
}

/**
 * 将 UTF-8 字符串编码为 base64url。
 * @param str 输入字符串
 * @returns base64url 字符串
 */
export function stringToBase64Url(str: string): string {
  const bytes = utf8Encode(str);
  return bytesToBase64Url(bytes);
}

/**
 * 将 base64url 字符串解码为 UTF-8 字符串。
 * @param input base64url 字符串
 * @returns 解码后的字符串
 */
export function base64UrlToString(input: string): string {
  const bytes = base64UrlToBytes(input);
  return utf8Decode(bytes);
}

// 纯 JS UTF-8 编码（优先使用 TextEncoder，否则回退到手动实现）
function utf8Encode(str: string): Uint8Array {
  if (typeof TextEncoder !== "undefined") {
    return new TextEncoder().encode(str);
  }
  const bytes: number[] = [];
  for (let i = 0; i < str.length; i++) {
    let c = str.charCodeAt(i);
    if (c < 0x80) {
      bytes.push(c);
    } else if (c < 0x800) {
      bytes.push(0xc0 | (c >> 6));
      bytes.push(0x80 | (c & 0x3f));
    } else if (c >= 0xd800 && c < 0xdc00) {
      // 代理对
      const low = str.charCodeAt(++i);
      c = 0x10000 + ((c & 0x3ff) << 10) + (low & 0x3ff);
      bytes.push(0xf0 | (c >> 18));
      bytes.push(0x80 | ((c >> 12) & 0x3f));
      bytes.push(0x80 | ((c >> 6) & 0x3f));
      bytes.push(0x80 | (c & 0x3f));
    } else {
      bytes.push(0xe0 | (c >> 12));
      bytes.push(0x80 | ((c >> 6) & 0x3f));
      bytes.push(0x80 | (c & 0x3f));
    }
  }
  return new Uint8Array(bytes);
}

// 纯 JS UTF-8 解码
function utf8Decode(bytes: Uint8Array): string {
  if (typeof TextDecoder !== "undefined") {
    return new TextDecoder("utf-8", { fatal: false }).decode(bytes);
  }
  let out = "";
  let i = 0;
  while (i < bytes.length) {
    const b = bytes[i++];
    if (b < 0x80) {
      out += String.fromCharCode(b);
    } else if (b < 0xe0) {
      const b1 = bytes[i++];
      out += String.fromCharCode(((b & 0x1f) << 6) | (b1 & 0x3f));
    } else if (b < 0xf0) {
      const b1 = bytes[i++];
      const b2 = bytes[i++];
      out += String.fromCharCode(((b & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f));
    } else {
      const b1 = bytes[i++];
      const b2 = bytes[i++];
      const b3 = bytes[i++];
      const cp = ((b & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
      const adj = cp - 0x10000;
      out += String.fromCharCode(0xd800 | (adj >> 10));
      out += String.fromCharCode(0xdc00 | (adj & 0x3ff));
    }
  }
  return out;
}

/**
 * 生成 UUID v4 格式字符串。
 * 使用 nanoid 自定义十六进制字母表实现，不依赖 Node crypto，兼容三端。
 * @returns 形如 "xxxxxxxx-xxxx-4xxx-yxxx-xxxxxxxxxxxx" 的 UUID v4
 */
export function uuid(): string {
  const h = hex32().split("");
  // version 4
  h[12] = "4";
  // variant: 顶部两位置为 10 → 8/9/a/b
  h[16] = ((parseInt(h[16], 16) & 0x3) | 0x8).toString(16);
  return (
    h.slice(0, 8).join("") +
    "-" +
    h.slice(8, 12).join("") +
    "-" +
    h.slice(12, 16).join("") +
    "-" +
    h.slice(16, 20).join("") +
    "-" +
    h.slice(20, 32).join("")
  );
}

/**
 * 生成短随机 id（默认 21 字符，nanoid 默认长度）。
 * @param size 长度
 * @returns 随机字符串
 */
export function randomId(size = 21): string {
  return customAlphabet(B64URL_CHARS, size)();
}

/**
 * 返回当前 unix 毫秒时间戳。兼容三端（Date.now 在所有目标环境均可用）。
 * @returns unix 毫秒
 */
export function nowMs(): number {
  return Date.now();
}
