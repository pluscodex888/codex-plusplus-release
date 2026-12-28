package service

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/go-redis/redis/v8"
)

const (
	contextSummaryCacheBudget  = 16 << 20
	contextSummaryCacheEntries = 256
	contextSummaryCacheItem    = 64 << 10
	contextSummaryCacheTTL     = 10 * time.Minute
	contextSummaryCacheTimeout = 200 * time.Millisecond
)

var ErrContextSummaryCacheConfig = errors.New("context_summary_cache_config_invalid")

type ContextSummaryCacheConfig struct {
	// Deployment must explicitly verify Redis maxmemory and the real host or
	// container budget. Default false deliberately leaves this optional cache off.
	Enabled                             bool
	MemoryVerified                      bool
	MaxBytes, MaxEntries, MaxEntryBytes int
	// Reads the smaller verified host/container headroom without blocking.
	// When nil, the opt-in cache owns a Linux memory monitor. Unsupported or
	// stale measurements bypass the cache; they never fall back to host-only RAM.
	HostAvailableBytes func() (uint64, bool)
}

type ContextSummaryCache struct {
	store        *model.ContextSummaryStore
	redis        *redis.Client
	config       ContextSummaryCacheConfig
	now          func() time.Time
	admission    chan struct{}
	bypassUntil  atomic.Int64
	memoryCancel context.CancelFunc
}

// A single small, persistent pool is created at service initialization, never
// per request. Its deadlines also bound TLS dial/auth and pool waits, which a
// context deadline alone does not uniformly bound in all redis/v8 dialers.
func NewContextSummaryCache(store *model.ContextSummaryStore, source *redis.Client, config ContextSummaryCacheConfig, now func() time.Time) (*ContextSummaryCache, error) {
	if store == nil {
		return nil, ErrContextSummaryCacheConfig
	}
	if now == nil {
		now = time.Now
	}
	if config.MaxBytes == 0 {
		config.MaxBytes = contextSummaryCacheBudget
	}
	if config.MaxEntries == 0 {
		config.MaxEntries = contextSummaryCacheEntries
	}
	if config.MaxEntryBytes == 0 {
		config.MaxEntryBytes = contextSummaryCacheItem
	}
	if config.MaxBytes < 8192 || config.MaxBytes > contextSummaryCacheBudget || config.MaxEntries < 1 || config.MaxEntries > contextSummaryCacheEntries || config.MaxEntryBytes < 256 || config.MaxEntryBytes > contextSummaryCacheItem {
		return nil, ErrContextSummaryCacheConfig
	}
	cache := &ContextSummaryCache{store: store, config: config, now: now, admission: make(chan struct{}, 2)}
	if !config.Enabled || !config.MemoryVerified || source == nil {
		return cache, nil
	}
	if config.HostAvailableBytes == nil {
		monitor := NewContextSummaryMemoryMonitor()
		memoryCtx, cancel := context.WithCancel(context.Background())
		cache.memoryCancel = cancel
		cache.config.HostAvailableBytes = monitor.AvailableBytes
		monitor.Start(memoryCtx)
	}
	options := *source.Options()
	options.Dialer = nil
	options.OnConnect = nil
	options.DialTimeout, options.ReadTimeout, options.WriteTimeout, options.PoolTimeout = contextSummaryCacheTimeout, contextSummaryCacheTimeout, contextSummaryCacheTimeout, contextSummaryCacheTimeout
	options.MaxRetries = -1
	options.PoolSize, options.MinIdleConns = 2, 0
	options.IdleTimeout = time.Minute
	cache.redis = redis.NewClient(&options)
	return cache, nil
}

func (c *ContextSummaryCache) Close() error {
	if c != nil && c.memoryCancel != nil {
		c.memoryCancel()
	}
	if c != nil && c.redis != nil {
		return c.redis.Close()
	}
	return nil
}

var contextSummaryCacheKeys = []string{
	"aiot:{context-summary-v2}:entries", "aiot:{context-summary-v2}:sizes",
	"aiot:{context-summary-v2}:versions", "aiot:{context-summary-v2}:lru",
	"aiot:{context-summary-v2}:expiry", "aiot:{context-summary-v2}:bytes",
}

// The entire namespace has six fixed keys and at most 256 members. All size,
// TTL, CAS, and eviction changes happen atomically across replicas. A partial
// Redis eviction/flush is repaired by dropping only this reconstructible cache.
// Costs use twice the encoded value plus 4 KiB per entry and 4 KiB namespace
// overhead; this is conservative accounting, not an RSS/process memory promise.
const contextSummaryCacheLua = `
local n=redis.call('HLEN',KEYS[1])
if n>256 or n~=redis.call('HLEN',KEYS[2]) or n~=redis.call('HLEN',KEYS[3]) or n~=redis.call('ZCARD',KEYS[4]) or n~=redis.call('ZCARD',KEYS[5]) or (n>0 and not redis.call('GET',KEYS[6])) then
 for _,k in ipairs(KEYS) do redis.call('DEL',k) end
end
local total=tonumber(redis.call('GET',KEYS[6]) or '4096')
local function persist()
 if redis.call('HLEN',KEYS[1])==0 then for _,k in ipairs(KEYS) do redis.call('DEL',k) end; total=4096; return end
 local ttl=redis.call('PTTL',KEYS[6])
 if ttl>0 then redis.call('SET',KEYS[6],total,'PX',ttl) else for _,k in ipairs(KEYS) do redis.call('DEL',k) end; total=4096 end
end
local function remove(id)
 local sz=tonumber(redis.call('HGET',KEYS[2],id) or '0')
 total=math.max(4096,total-sz)
 redis.call('HDEL',KEYS[1],id); redis.call('HDEL',KEYS[2],id); redis.call('HDEL',KEYS[3],id)
 redis.call('ZREM',KEYS[4],id); redis.call('ZREM',KEYS[5],id)
end
local now=tonumber(ARGV[4])
local expired=redis.call('ZRANGEBYSCORE',KEYS[5],'-inf',now,'LIMIT',0,256)
for _,id in ipairs(expired) do remove(id) end
persist()
local field=ARGV[2]
if ARGV[1]=='read' then
 if redis.call('HGET',KEYS[3],field)~=ARGV[3] then return nil end
 if redis.call('HSTRLEN',KEYS[1],field)>65536 then remove(field); persist(); return nil end
 local value=redis.call('HGET',KEYS[1],field)
 if value then redis.call('ZADD',KEYS[4],now,field) end
 return value
end
local payload=ARGV[5]
local expiry=tonumber(ARGV[6])
local budget=tonumber(ARGV[7]); local capacity=tonumber(ARGV[8]); local single=tonumber(ARGV[9])
local cost=2*string.len(payload)+4096
if expiry<=now or string.len(payload)>single or cost+4096>budget then return 0 end
local previous=redis.call('HGET',KEYS[3],field)
if previous and previous>ARGV[3] then return 0 end
if previous then remove(field) end
for i=1,256 do
 if total+cost<=budget and redis.call('HLEN',KEYS[1])<capacity then break end
 local oldest=redis.call('ZRANGE',KEYS[4],0,0)[1]
 if not oldest then break end
 remove(oldest)
end
if total+cost>budget or redis.call('HLEN',KEYS[1])>=capacity then return 0 end
redis.call('HSET',KEYS[1],field,payload); redis.call('HSET',KEYS[2],field,cost); redis.call('HSET',KEYS[3],field,ARGV[3])
redis.call('ZADD',KEYS[4],now,field); redis.call('ZADD',KEYS[5],expiry,field)
redis.call('SET',KEYS[6],total+cost)
local earliest=tonumber(redis.call('ZRANGE',KEYS[5],0,0,'WITHSCORES')[2])
local ttl=math.max(1,math.min(600000,earliest-now))
for _,k in ipairs(KEYS) do redis.call('PEXPIRE',k,ttl) end
return 1
`

type contextSummaryCacheRecord struct {
	SnapshotID            string `json:"id"`
	LifecycleEpoch        int64  `json:"epoch"`
	Revision              int64  `json:"revision"`
	SummaryRevision       int64  `json:"summary_revision"`
	SummarySourceRevision int64  `json:"source_revision"`
	SourceDigest          string `json:"source_digest"`
	ExpiresAt             int64  `json:"expires_at"`
	Ciphertext            string `json:"ciphertext"`
}

func contextSummaryCacheVersion(s *model.ContextSummarySnapshot) string {
	return fmt.Sprintf("%020d:%020d:%020d", s.LifecycleEpoch, s.Revision, s.SummaryRevision)
}

func contextSummaryCacheMemorySafe(info string, available uint64, budget int) bool {
	values := map[string]uint64{}
	for _, line := range strings.Split(info, "\n") {
		parts := strings.SplitN(strings.TrimSpace(line), ":", 2)
		if len(parts) != 2 {
			continue
		}
		if parts[0] != "maxmemory" && parts[0] != "used_memory" && parts[0] != "used_memory_rss" {
			continue
		}
		v, err := strconv.ParseUint(parts[1], 10, 64)
		if err != nil {
			return false
		}
		values[parts[0]] = v
	}
	max, used, rss := values["maxmemory"], values["used_memory"], values["used_memory_rss"]
	if max == 0 || used == 0 || rss == 0 || available < 256<<20 {
		return false
	}
	// Divide before multiplying so malformed/huge INFO counters cannot wrap.
	threshold := max / 5 * 4
	reserve := uint64(budget)
	return used < threshold && rss < threshold && reserve < threshold-used && reserve < threshold-rss && available > reserve
}

func (c *ContextSummaryCache) memorySafe(ctx context.Context) bool {
	available, known := c.config.HostAvailableBytes()
	if !known {
		return false
	}
	info, err := c.redis.Info(ctx, "memory").Result()
	return err == nil && contextSummaryCacheMemorySafe(info, available, c.config.MaxBytes)
}

// Cache work has no waiting queue. At most two operations hold source objects;
// all other callers immediately use the durable path. A short shared breaker
// prevents every foreground request from paying a failed Redis round trip.
func (c *ContextSummaryCache) beginCache() bool {
	if c == nil || c.redis == nil || c.now().UnixNano() < c.bypassUntil.Load() {
		return false
	}
	available, known := c.config.HostAvailableBytes()
	if !known || available < 256<<20 {
		c.bypassUntil.Store(c.now().Add(5 * time.Second).UnixNano())
		return false
	}
	select {
	case c.admission <- struct{}{}:
		return true
	default:
		return false
	}
}

func (c *ContextSummaryCache) finishCache(err error) {
	if err != nil && !errors.Is(err, redis.Nil) && !errors.Is(err, context.Canceled) {
		c.bypassUntil.Store(c.now().Add(5 * time.Second).UnixNano())
	}
	<-c.admission
}

// Put caches only a current summary ciphertext. Exact records, raw histories,
// credentials, images, and attachment payloads never enter Redis here.
// False means cache bypass, not a failed durable summary publication.
func (c *ContextSummaryCache) Put(ctx context.Context, scope model.ContextSummaryScope, branch string, snapshot *model.ContextSummarySnapshot) bool {
	if c == nil || c.redis == nil || snapshot == nil || !strings.HasPrefix(string(snapshot.SummaryCiphertext), "css2:") || len(snapshot.SummaryCiphertext) > c.config.MaxEntryBytes {
		return false
	}
	if !c.beginCache() {
		return false
	}
	var cacheErr error
	defer func() { c.finishCache(cacheErr) }()
	meta, err := c.store.Metadata(ctx, scope, branch)
	if err != nil || meta.ID != snapshot.ID || contextSummaryCacheVersion(meta) != contextSummaryCacheVersion(snapshot) || meta.SourceDigest != snapshot.SourceDigest {
		return false
	}
	expires := c.now().Add(contextSummaryCacheTTL).UnixMilli()
	if expires > meta.ExpiresAt {
		expires = meta.ExpiresAt
	}
	if expires <= c.now().UnixMilli() {
		return false
	}
	record := contextSummaryCacheRecord{SnapshotID: meta.ID, LifecycleEpoch: meta.LifecycleEpoch, Revision: meta.Revision, SummaryRevision: meta.SummaryRevision, SummarySourceRevision: meta.SummarySourceRevision, SourceDigest: meta.SourceDigest, ExpiresAt: expires, Ciphertext: string(snapshot.SummaryCiphertext)}
	payload, err := common.Marshal(record)
	if err != nil || len(payload) > c.config.MaxEntryBytes {
		return false
	}
	cacheCtx, cancel := context.WithTimeout(ctx, contextSummaryCacheTimeout)
	defer cancel()
	if !c.memorySafe(cacheCtx) {
		cacheErr = ErrContextSummaryCacheConfig
		return false
	}
	value, err := c.redis.Eval(cacheCtx, contextSummaryCacheLua, contextSummaryCacheKeys, "write", meta.ID, contextSummaryCacheVersion(meta), c.now().UnixMilli(), string(payload), expires, c.config.MaxBytes, c.config.MaxEntries, c.config.MaxEntryBytes).Int64()
	cacheErr = err
	return err == nil && value == 1
}

// CurrentSummary always validates the current durable epoch and revisions.
// Redis errors, stale versions, expiry, or bad records fall back to cold SQL.
// It deliberately returns no ExactCiphertext, including on a cold cache miss.
func (c *ContextSummaryCache) CurrentSummary(ctx context.Context, scope model.ContextSummaryScope, branch string) (*model.ContextSummarySnapshot, error) {
	if c == nil || c.store == nil {
		return nil, model.ErrContextSummaryInvalid
	}
	if c.beginCache() {
		meta, err := c.store.Metadata(ctx, scope, branch)
		if err != nil {
			c.finishCache(nil)
			return nil, err
		}
		cacheCtx, cancel := context.WithTimeout(ctx, contextSummaryCacheTimeout)
		payload, readErr := c.redis.Eval(cacheCtx, contextSummaryCacheLua, contextSummaryCacheKeys, "read", meta.ID, contextSummaryCacheVersion(meta), c.now().UnixMilli()).Text()
		cancel()
		c.finishCache(readErr)
		if readErr == nil && len(payload) <= c.config.MaxEntryBytes {
			var record contextSummaryCacheRecord
			if common.Unmarshal([]byte(payload), &record) == nil && record.SnapshotID == meta.ID && record.LifecycleEpoch == meta.LifecycleEpoch && record.Revision == meta.Revision && record.SummaryRevision == meta.SummaryRevision && record.SummarySourceRevision == meta.SummarySourceRevision && record.SourceDigest == meta.SourceDigest && record.ExpiresAt > c.now().UnixMilli() && record.ExpiresAt <= meta.ExpiresAt && strings.HasPrefix(record.Ciphertext, "css2:") {
				meta.SummaryCiphertext = model.ContextSummaryCiphertext(record.Ciphertext)
				return meta, nil
			}
		}
	}
	snapshot, err := c.store.CurrentSummary(ctx, scope, branch)
	if err != nil {
		return nil, err
	}
	// Cache warming is explicit via Put after publication. A miss does not add
	// another INFO/EVAL wait to the foreground path or renew entry lifetimes.
	return snapshot, nil
}
