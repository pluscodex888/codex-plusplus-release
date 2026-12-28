/**
 * 序列号重放保护
 *
 * 维护已见 seq 集合（最近 1024 个），
 * 检测重放（重复 seq）和间隙（跳过 seq）。
 */

export type SeqCheckResult = 'ok' | 'replay' | 'gap';

/**
 * 序列号重放保护守卫。
 *
 * 用法：
 * ```typescript
 * const guard = new SeqReplayGuard();
 * guard.mark(1);
 * guard.check(1); // "replay"
 * guard.check(2); // "ok"
 * guard.check(5); // "gap"
 * ```
 */
export class SeqReplayGuard {
  /** 已见 seq 集合 */
  private readonly seen: Set<number> = new Set();
  /** seq 按插入顺序（用于淘汰旧条目） */
  private readonly order: number[] = [];
  /** 最大保留条目数 */
  private readonly maxSeqs: number;
  /** 已见最大 seq（用于 gap 检测） */
  private maxSeen: number = -1;

  /**
   * @param maxSeqs - 最大保留 seq 条目数，默认 1024
   */
  constructor(maxSeqs: number = 1024) {
    this.maxSeqs = maxSeqs;
  }

  /**
   * 检查 seq 是否可通过（不修改状态）。
   *
   * @param seq - 待检查的序列号
   * @returns "ok"（正常）、"replay"（重复）、"gap"（跳号）
   */
  check(seq: number): SeqCheckResult {
    if (this.seen.has(seq)) {
      return 'replay';
    }

    // 首次接收任何 seq 视为 ok
    if (this.maxSeen < 0) {
      return 'ok';
    }

    // seq 超出当前最大 + 1，说明有跳号
    if (seq > this.maxSeen + 1) {
      return 'gap';
    }

    return 'ok';
  }

  /**
   * 标记 seq 为已见（添加到集合，淘汰旧条目）。
   *
   * @param seq - 待标记的序列号
   */
  mark(seq: number): void {
    if (this.seen.has(seq)) {
      return;
    }

    this.seen.add(seq);
    this.order.push(seq);

    if (seq > this.maxSeen) {
      this.maxSeen = seq;
    }

    // 淘汰旧条目
    while (this.order.length > this.maxSeqs) {
      const oldest = this.order.shift();
      if (oldest !== undefined) {
        this.seen.delete(oldest);
      }
    }
  }

  /**
   * 获取当前已跟踪的 seq 数量。
   */
  get size(): number {
    return this.seen.size;
  }

  /**
   * 获取已见最大 seq。
   */
  get highest(): number {
    return this.maxSeen;
  }
}
