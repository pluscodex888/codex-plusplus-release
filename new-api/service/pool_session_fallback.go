package service

import (
	"context"
	"crypto/sha256"
	"fmt"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/poolwire"
)

const PoolSessionFallbackDuration = 10 * time.Minute

type poolSessionFallbackShard struct {
	sync.Mutex
	items map[string]poolwire.SessionFallback
}

var poolSessionFallbackMemory [32]poolSessionFallbackShard

func poolSessionFallbackKey(request model.PoolStageRequest, session string) string {
	if request.UserID <= 0 || session == "" || !request.AllowCrossPool {
		return ""
	}
	return fmt.Sprintf("newapi:pool-session-fallback:v1:%x", sha256.Sum256([]byte(fmt.Sprintf(
		"%d\x00%s\x00%s\x00%s\x00%s\x00%s", request.UserID, session, request.PlanRevision,
		request.RequestedPool, request.RequestedProvider, request.RequestedModel))))
}

// The deadline never slides, and concurrent failures can only move forward.
// A Redis error degrades to bounded local state; it never blocks inference.
func poolSessionFallbackState(key string, next *poolwire.SessionFallback, now int64) poolwire.SessionFallback {
	if key == "" {
		return poolwire.SessionFallback{}
	}
	if common.RedisEnabled && common.RDB != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
		defer cancel()
		var raw string
		var err error
		if next == nil {
			raw, err = common.RDB.Get(ctx, key).Result()
		} else {
			raw, err = common.RDB.Eval(ctx, `
local now=tonumber(ARGV[1]); local stage=tonumber(ARGV[2]); local untilAt=tonumber(ARGV[3])
local raw=redis.call('GET',KEYS[1])
if raw then
 local ok,old=pcall(cjson.decode,raw)
 if ok and tonumber(old.retry_at) and old.retry_at>now then
  stage=math.max(stage,old.next_stage); untilAt=old.retry_at
 end
end
if untilAt<=now then return '' end
local value=cjson.encode({next_stage=stage,retry_at=untilAt})
redis.call('SET',KEYS[1],value,'EX',untilAt-now)
return value`, []string{key}, now, next.NextStage, next.RetryAt).Text()
		}
		if err == nil {
			var result poolwire.SessionFallback
			if common.UnmarshalJsonStr(raw, &result) == nil && result.RetryAt > now && result.RetryAt <= now+600 && result.NextStage > 0 && result.NextStage <= 17 {
				return result
			}
			return poolwire.SessionFallback{}
		}
	}
	digest := sha256.Sum256([]byte(key))
	shard := &poolSessionFallbackMemory[int(digest[0])%len(poolSessionFallbackMemory)]
	shard.Lock()
	defer shard.Unlock()
	if shard.items == nil {
		shard.items = make(map[string]poolwire.SessionFallback)
	}
	old := shard.items[key]
	if old.RetryAt <= now {
		delete(shard.items, key)
		old = poolwire.SessionFallback{}
	}
	if next == nil || next.RetryAt <= now {
		return old
	}
	value := *next
	if old.RetryAt > now {
		value.RetryAt = old.RetryAt
		if old.NextStage > value.NextStage {
			value.NextStage = old.NextStage
		}
	}
	if len(shard.items) >= 256 {
		for candidate, entry := range shard.items {
			if entry.RetryAt <= now {
				delete(shard.items, candidate)
			}
		}
	}
	if len(shard.items) >= 256 {
		for candidate := range shard.items {
			delete(shard.items, candidate)
			break
		}
	}
	shard.items[key] = value
	return value
}

func recordPoolSessionFailure(request model.PoolStageRequest, authorization poolRequestAuthorization, receipt poolwire.Claims, now time.Time) {
	// A late failure means the provider emitted provisional text and then
	// terminated without a usable completion. The current response is never
	// replayed, but the next request in this authenticated session must still
	// advance to the next configured layer. Keep rejecting an inconsistent
	// ordinary failure that claims committed output; only the explicit
	// late_failure outcome carries that meaning.
	if !receipt.SessionFallbackEligible || authorization.SessionFallback == nil ||
		(receipt.Outcome != "failure" && receipt.Outcome != "late_failure") ||
		(receipt.Outcome == "failure" && receipt.OutputCommitted) ||
		authorization.ExactTarget != nil || authorization.TimedPool || receipt.StageIndex < 0 || receipt.StageIndex >= 17 {
		return
	}
	key := poolSessionFallbackKey(request, authorization.SessionKey)
	failureAt := receipt.IssuedAt
	if failureAt > now.Unix() {
		failureAt = now.Unix()
	}
	until := failureAt + int64(PoolSessionFallbackDuration/time.Second)
	if authorization.SessionFallback != nil && authorization.SessionFallback.RetryAt > 0 {
		until = authorization.SessionFallback.RetryAt
	}
	if key == "" || until <= now.Unix() {
		return
	}
	nextStage := receipt.StageIndex + 1
	if receipt.SessionFallbackLastStage {
		nextStage = receipt.StageIndex
	}
	// A one-layer plan naturally retries its only entry on every new request.
	if nextStage == 0 {
		return
	}
	value := poolwire.SessionFallback{NextStage: nextStage, RetryAt: until}
	poolSessionFallbackState(key, &value, now.Unix())
}
