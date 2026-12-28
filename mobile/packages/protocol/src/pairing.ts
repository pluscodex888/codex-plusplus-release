import { z } from "zod";
import { isBase64Url } from "./ids.js";

/**
 * 配对码 schema：6 位数字字符串。
 */
export const PairingCodeSchema = z
  .string()
  .regex(/^\d{6}$/, "配对码必须为 6 位数字");

export type PairingCode = z.infer<typeof PairingCodeSchema>;

/**
 * base64url 公钥字符串 schema。
 */
export const Base64UrlStringSchema = z
  .string()
  .refine((v) => isBase64Url(v), {
    message: "必须是合法的 base64url 字符串",
  });

/**
 * 配对请求 schema。
 * Mobile -> Host（经 Relay 中转）。
 * mobilePub 用配对码作为 AES-GCM 密钥加密传输。
 */
export const PairingRequestSchema = z.object({
  /** Host 标识 */
  hostId: z.string().min(1),
  /** Mobile 设备标识（由 Mobile 端生成） */
  mobileId: z.string().min(1),
  /** 6 位配对码 */
  code: PairingCodeSchema,
  /** Mobile ECDH 公钥（base64url） */
  mobilePub: Base64UrlStringSchema,
  /** Mobile 临时公钥（base64url，用于派生 sessionKey） */
  mobileEphemeralPub: Base64UrlStringSchema,
  /** 客户端时间戳 */
  ts: z.number().int().nonnegative(),
});

export type PairingRequest = z.infer<typeof PairingRequestSchema>;

/**
 * 配对响应 schema。
 * Host -> Mobile（经 Relay 中转）。
 * sessionToken 用派生的 sessionKey 加密。
 */
export const PairingResponseSchema = z.object({
  /** Host 标识 */
  hostId: z.string().min(1),
  /** Mobile 设备标识 */
  mobileId: z.string().min(1),
  /** Host ECDH 公钥（base64url） */
  hostPub: Base64UrlStringSchema,
  /** Host 临时公钥（base64url，用于派生 sessionKey） */
  hostEphemeralPub: Base64UrlStringSchema,
  /** 会话令牌（base64url，加密后） */
  sessionToken: Base64UrlStringSchema,
  /** 会话过期时间（unix ms） */
  expiresAt: z.number().int().nonnegative(),
  /** Relay WSS 地址 */
  relayUrl: z.string().min(1),
});

export type PairingResponse = z.infer<typeof PairingResponseSchema>;

/**
 * Host 注册到 Relay 的请求 schema。
 */
export const HostRegisterSchema = z.object({
  /** Host 标识（由 Host 端生成） */
  hostId: z.string().min(1),
  /** Host 公钥指纹（base64url） */
  hostPubFingerprint: Base64UrlStringSchema,
  /** Relay WSS 地址 */
  relayUrl: z.string().min(1),
  /** Host 版本 */
  version: z.string().min(1).optional(),
});

export type HostRegister = z.infer<typeof HostRegisterSchema>;

/**
 * Host 注册响应 schema。
 */
export const HostRegisterResponseSchema = z.object({
  hostId: z.string().min(1),
  /** Host 令牌（base64url，后续 WSS 连接使用） */
  hostToken: Base64UrlStringSchema,
  /** 已分配的 Relay WSS 地址 */
  relayUrl: z.string().min(1),
  /** 注册时间 */
  registeredAt: z.number().int().nonnegative(),
});

export type HostRegisterResponse = z.infer<typeof HostRegisterResponseSchema>;

/**
 * 配对码 TTL（毫秒）。默认 5 分钟。
 */
export const PAIRING_CODE_TTL_MS = 5 * 60 * 1000;

/**
 * 会话 TTL（毫秒）。默认 24 小时。
 */
export const SESSION_TTL_MS = 24 * 60 * 60 * 1000;

/**
 * 生成 6 位配对码（纯随机，不依赖 Node crypto）。
 * @returns 6 位数字字符串
 */
export function generatePairingCode(): PairingCode {
  // 使用 Math.random 生成 6 位数字
  // 注意：配对码本身的安全由 5 分钟 TTL + 一次性 + 限速保证
  const max = 1000000;
  const n = Math.floor(Math.random() * max);
  return n.toString().padStart(6, "0");
}

/**
 * 校验配对码格式。
 * @param code 配对码字符串
 * @returns 合法返回 true
 */
export function isValidPairingCode(code: string): boolean {
  return PairingCodeSchema.safeParse(code).success;
}
