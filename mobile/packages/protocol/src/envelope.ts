import { z } from "zod";
import { uuid, nowMs } from "./ids.js";

/**
 * 协议版本。当前为 1。
 */
export const PROTOCOL_VERSION = 1 as const;

/**
 * 信封类型枚举。
 * - request: 请求
 * - event: 事件（服务端推送）
 * - response: 响应（对应某个请求）
 * - error: 错误（对应某个请求）
 */
export const EnvelopeTypeSchema = z.enum(["request", "event", "response", "error"]);

export type EnvelopeType = z.infer<typeof EnvelopeTypeSchema>;

/**
 * 内层 Mobile Protocol payload：JSON/string 明文。
 * 整个信封会在外层 WireMessage.payload 中进行 AES-GCM 加密。
 */
export const PayloadSchema = z.string();

/**
 * 信封 schema。
 * 统一信封结构，所有 wire 通信均使用此结构。
 * payload 是业务 JSON/string；信封序列化后由 wire 加密层整体加密。
 */
export const EnvelopeSchema = z
  .object({
    v: z.literal(PROTOCOL_VERSION),
    type: EnvelopeTypeSchema,
    id: z.string().min(1),
    ref: z.string().min(1).optional(),
    action: z.string().optional(),
    event: z.string().optional(),
    payload: PayloadSchema,
    seq: z.number().int().nonnegative(),
    ts: z.number().int().nonnegative(),
    idempotencyKey: z.string().optional(),
  })
  .superRefine((val, ctx) => {
    if (val.type === "request" && !val.action) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message: "request 类型信封必须包含 action 字段",
        path: ["action"],
      });
    }
    if (val.type === "event" && !val.event) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message: "event 类型信封必须包含 event 字段",
        path: ["event"],
      });
    }
    if ((val.type === "response" || val.type === "error") && !val.ref) {
      ctx.addIssue({
        code: z.ZodIssueCode.custom,
        message: `${val.type} 类型信封必须包含 ref 字段`,
        path: ["ref"],
      });
    }
  });

export type Envelope = z.infer<typeof EnvelopeSchema>;

/**
 * 创建信封输入参数。
 */
export interface CreateEnvelopeInput {
  type: EnvelopeType;
  id?: string;
  ref?: string;
  action?: string;
  event?: string;
  payload?: string;
  seq: number;
  ts?: number;
  idempotencyKey?: string;
}

/**
 * 创建一个信封对象。自动填充 id（UUID v4）和 ts（当前时间）。
 * @param input 信封字段
 * @returns 信封对象
 */
export function createEnvelope(input: CreateEnvelopeInput): Envelope {
  const envelope: Envelope = {
    v: PROTOCOL_VERSION,
    type: input.type,
    id: input.id ?? uuid(),
    payload: input.payload ?? "",
    seq: input.seq,
    ts: input.ts ?? nowMs(),
  };
  if (input.ref !== undefined) envelope.ref = input.ref;
  if (input.action !== undefined) envelope.action = input.action;
  if (input.event !== undefined) envelope.event = input.event;
  if (input.idempotencyKey !== undefined) envelope.idempotencyKey = input.idempotencyKey;
  return envelope;
}

/**
 * 校验信封对象是否合法。
 * @param value 待校验值
 * @returns 合法返回 true，否则 false
 */
export function validateEnvelope(value: unknown): value is Envelope {
  return EnvelopeSchema.safeParse(value).success;
}

/**
 * 解析信封对象。失败时抛出 ZodError。
 * @param value 待解析值
 * @returns 信封对象
 */
export function parseEnvelope(value: unknown): Envelope {
  return EnvelopeSchema.parse(value);
}
