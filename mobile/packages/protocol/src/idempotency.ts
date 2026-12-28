/**
 * 幂等键存储。
 * 记录已处理 idempotencyKey（最近 maxSize 个），并缓存对应响应。
 * 纯 JS 实现，兼容三端。
 */

/**
 * 默认缓存容量。
 */
export const DEFAULT_IDEMPOTENCY_MAX = 4096;

/**
 * 幂等检查结果。
 * - new: 新键，未处理过
 * - replay: 重复键，已处理过
 */
export type IdempotencyCheckResult = "new" | "replay";

/**
 * 幂等存储条目。
 */
interface IdempotencyEntry<V> {
  value: V;
  order: number;
}

/**
 * 幂等键存储与响应缓存。
 * 维护 LRU 式淘汰（最近 maxSize 个）。
 */
export class IdempotencyStore<V = unknown> {
  private readonly store: Map<string, IdempotencyEntry<V>>;
  private order = 0;
  private readonly maxSize: number;

  /**
   * @param maxSize 最大缓存条目数，默认 4096
   */
  constructor(maxSize: number = DEFAULT_IDEMPOTENCY_MAX) {
    if (maxSize <= 0) {
      throw new Error("maxSize 必须为正整数");
    }
    this.maxSize = Math.floor(maxSize);
    this.store = new Map();
  }

  /**
   * 检查 key 是否已处理。不修改内部状态。
   * @param key 幂等键；为空/undefined 时视为无幂等要求，返回 "new"
   * @returns "new" | "replay"
   */
  check(key: string | undefined | null): IdempotencyCheckResult {
    if (key === undefined || key === null || key === "") {
      return "new";
    }
    return this.store.has(key) ? "replay" : "new";
  }

  /**
   * 记录幂等键与对应响应缓存。若已存在则更新值。
   * @param key 幂等键；为空时不记录
   * @param value 响应缓存
   */
  set(key: string, value: V): void {
    if (!key) {
      return;
    }
    if (this.store.has(key)) {
      // 更新已存在条目
      this.store.set(key, { value, order: this.order++ });
      return;
    }
    if (this.store.size >= this.maxSize) {
      this.evictOldest();
    }
    this.store.set(key, { value, order: this.order++ });
  }

  /**
   * 获取缓存的响应。不存在时返回 undefined。
   * @param key 幂等键
   * @returns 缓存值或 undefined
   */
  get(key: string): V | undefined {
    const entry = this.store.get(key);
    return entry?.value;
  }

  /**
   * 原子地检查并记录。若为 "new" 则写入 value，若为 "replay" 则返回缓存值。
   * @param key 幂等键
   * @param value 新响应值
   * @returns { result, cached } result 为检查结果；cached 为命中时的缓存值
   */
  checkAndSet(key: string | undefined, value: V): {
    result: IdempotencyCheckResult;
    cached?: V;
  } {
    if (key === undefined || key === null || key === "") {
      return { result: "new" };
    }
    if (this.store.has(key)) {
      return { result: "replay", cached: this.get(key) };
    }
    this.set(key, value);
    return { result: "new" };
  }

  /**
   * 当前缓存条目数。
   */
  get size(): number {
    return this.store.size;
  }

  /**
   * 重置存储。
   */
  reset(): void {
    this.store.clear();
    this.order = 0;
  }

  private evictOldest(): void {
    let oldestKey: string | null = null;
    let oldestOrder = Infinity;
    for (const [k, v] of this.store) {
      if (v.order < oldestOrder) {
        oldestOrder = v.order;
        oldestKey = k;
      }
    }
    if (oldestKey !== null) {
      this.store.delete(oldestKey);
    }
  }
}
