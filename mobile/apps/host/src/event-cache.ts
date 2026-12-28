export interface CacheEntry {
  id: string;
  event: string;
  data: any;
  ts: number;
}

export class EventCache {
  private cache: CacheEntry[] = [];
  private maxSize: number;

  constructor(maxSize = 1000) {
    this.maxSize = maxSize;
  }

  addEvent(event: string, data: any): CacheEntry {
    const entry: CacheEntry = {
      id: 'evt-' + Date.now() + '-' + Math.random().toString(36).slice(2, 8),
      event,
      data,
      ts: Date.now(),
    };
    this.cache.push(entry);
    if (this.cache.length > this.maxSize) {
      this.cache = this.cache.slice(-this.maxSize);
    }
    return entry;
  }

  getRecent(limit = 50): CacheEntry[] {
    return this.cache.slice(-limit).reverse();
  }

  getByEvent(event: string, limit = 50): CacheEntry[] {
    return this.cache.filter(e => e.event === event).slice(-limit).reverse();
  }

  get size(): number {
    return this.cache.length;
  }

  clear(): void {
    this.cache = [];
  }
}
