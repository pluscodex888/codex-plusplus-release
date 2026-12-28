/**
 * 序列号校验工具。
 * 维护已见 seq 集合（滑动窗口最近 1024 个），检测重放和跳跃。
 * 纯 JS 实现，兼容三端。
 */

/**
 * 序列号检查结果。
 * - ok: 正常，可接受
 * - replay: 重复（已见过该 seq）
 * - gap: 跳跃（seq > maxSeen + 1，疑似丢消息）
 */
export type SeqCheckResult = "ok" | "replay" | "gap";

/**
 * 默认滑动窗口大小。
 */
export const DEFAULT_SEQ_WINDOW = 1024;

/**
 * 序列号追踪器。
 * 维护已见 seq 集合（最近 maxSize 个），提供重放与跳跃检测。
 * 注意：mark 与 check 应配合使用，先 check 决定是否接受，接受后 mark。
 */
export class SeqTracker {
  private readonly seen: Map<number, number>;
  private order = 0;
  private maxSeq = -1;
  private readonly maxSize: number;

  /**
   * @param maxSize 滑动窗口大小，默认 1024
   */
  constructor(maxSize: number = DEFAULT_SEQ_WINDOW) {
    if (maxSize <= 0) {
      throw new Error("maxSize 必须为正整数");
    }
    this.maxSize = Math.floor(maxSize);
    this.seen = new Map();
  }

  /**
   * 检查 seq 是否可接受，不修改内部状态。
   * @param seq 序列号
   * @returns "ok" | "replay" | "gap"
   */
  check(seq: number): SeqCheckResult {
    if (!Number.isInteger(seq) || seq < 0) {
      return "gap";
    }
    if (this.seen.has(seq)) {
      return "replay";
    }
    if (this.maxSeq >= 0 && seq > this.maxSeq + 1) {
      return "gap";
    }
    return "ok";
  }

  /**
   * 记录已见 seq。若窗口已满，淘汰最旧的条目。
   * @param seq 序列号
   */
  mark(seq: number): void {
    if (!Number.isInteger(seq) || seq < 0) {
      return;
    }
    if (this.seen.has(seq)) {
      return;
    }
    if (this.seen.size >= this.maxSize) {
      this.evictOldest();
    }
    this.seen.set(seq, this.order++);
    if (seq > this.maxSeq) {
      this.maxSeq = seq;
    }
  }

  /**
   * 原子地检查并记录 seq。
   * @param seq 序列号
   * @returns 检查结果；若为 "ok" 则同时 mark
   */
  checkAndMark(seq: number): SeqCheckResult {
    const result = this.check(seq);
    if (result === "ok") {
      this.mark(seq);
    }
    return result;
  }

  /**
   * 当前已记录的 seq 数量。
   */
  get size(): number {
    return this.seen.size;
  }

  /**
   * 已见过的最大 seq。若无记录返回 -1。
   */
  get max(): number {
    return this.maxSeq;
  }

  /**
   * 重置追踪器状态。
   */
  reset(): void {
    this.seen.clear();
    this.order = 0;
    this.maxSeq = -1;
  }

  private evictOldest(): void {
    let oldestKey: number | null = null;
    let oldestOrder = Infinity;
    for (const [k, v] of this.seen) {
      if (v < oldestOrder) {
        oldestOrder = v;
        oldestKey = k;
      }
    }
    if (oldestKey !== null) {
      this.seen.delete(oldestKey);
    }
  }
}

/**
 * 校验 seq 是否为合法的非负整数。
 * @param seq 待校验值
 * @returns 合法返回 true
 */
export function validateSeq(seq: unknown): seq is number {
  return typeof seq === "number" && Number.isInteger(seq) && seq >= 0;
}
