import { z } from "zod";

/**
 * 错误码枚举。
 * - INVALID_ENVELOPE: 信封结构不合法或字段缺失
 * - UNKNOWN_ACTION: 请求动作未知
 * - INVALID_PAYLOAD: payload 解密后不匹配动作 schema
 * - IDEMPOTENT_REPLAY: 幂等键重复（已处理）
 * - SEQ_REPLAY: 序列号重复
 * - SEQ_GAP: 序列号跳跃（疑似丢消息）
 * - UNAUTHORIZED: 未授权或 token 无效
 * - PAIRING_EXPIRED: 配对码已过期
 * - PAIRING_CONSUMED: 配对码已被使用
 * - RATE_LIMITED: 限速触发
 * - INTERNAL: 内部错误
 * - HOST_UNAVAILABLE: Host 不可达
 * - TURN_NOT_FOUND: turnId 不存在
 * - THREAD_NOT_FOUND: threadId 不存在
 * - ATTACHMENT_EXPIRED: 附件 ticket 已过期
 */
export const ErrorCodeSchema = z.enum([
  "INVALID_ENVELOPE",
  "UNKNOWN_ACTION",
  "INVALID_PAYLOAD",
  "IDEMPOTENT_REPLAY",
  "SEQ_REPLAY",
  "SEQ_GAP",
  "UNAUTHORIZED",
  "PAIRING_EXPIRED",
  "PAIRING_CONSUMED",
  "RATE_LIMITED",
  "INTERNAL",
  "HOST_UNAVAILABLE",
  "TURN_NOT_FOUND",
  "THREAD_NOT_FOUND",
  "ATTACHMENT_EXPIRED",
]);

export type ErrorCode = z.infer<typeof ErrorCodeSchema>;

/**
 * 错误 payload schema（解密后的内容）。
 */
export const ErrorPayloadSchema = z.object({
  code: ErrorCodeSchema,
  message: z.string().min(1),
  details: z.unknown().optional(),
});

export type ErrorPayload = z.infer<typeof ErrorPayloadSchema>;

/**
 * 协议错误类，携带标准错误码。
 */
export class ProtocolError extends Error {
  public readonly code: ErrorCode;
  public readonly details?: unknown;

  constructor(code: ErrorCode, message: string, details?: unknown) {
    super(message);
    this.name = "ProtocolError";
    this.code = code;
    this.details = details;
  }

  /**
   * 转换为 ErrorPayload。
   * @returns 错误 payload
   */
  toPayload(): ErrorPayload {
    const payload: ErrorPayload = {
      code: this.code,
      message: this.message,
    };
    if (this.details !== undefined) {
      payload.details = this.details;
    }
    return payload;
  }
}

/**
 * 创建错误 payload 对象。
 * @param code 错误码
 * @param message 错误信息
 * @param details 可选详情
 * @returns ErrorPayload 对象
 */
export function createError(
  code: ErrorCode,
  message: string,
  details?: unknown,
): ErrorPayload {
  const payload: ErrorPayload = { code, message };
  if (details !== undefined) {
    payload.details = details;
  }
  return payload;
}

/**
 * 创建 ProtocolError 实例。
 * @param code 错误码
 * @param message 错误信息
 * @param details 可选详情
 * @returns ProtocolError 实例
 */
export function createProtocolError(
  code: ErrorCode,
  message: string,
  details?: unknown,
): ProtocolError {
  return new ProtocolError(code, message, details);
}
