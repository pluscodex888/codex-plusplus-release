package auth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	ce "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

const poolRouteNoticeHeader = "X-Aiopentool-Route-Notice"

type poolRouteNotice struct {
	Version        int    `json:"version"`
	RequestID      string `json:"request_id"`
	RequestedModel string `json:"requested_model"`
	ActualModel    string `json:"actual_model"`
	StageIndex     int    `json:"stage_index"`
	Kind           string `json:"kind"`
	Reason         string `json:"reason"`
	RetryAt        int64  `json:"retry_at"`
}

type poolFallbackLease struct {
	Stage  int
	Until  int64
	Reason string
}
type poolFallbackShard struct {
	sync.Mutex
	items map[[32]byte]poolFallbackLease
}

// Bounded, sharded, no I/O under lock. A restart loses only a short preference;
// it retries the original model, never restores an unverified provider target.
type poolFallbackLeases struct{ shards [32]poolFallbackShard }

func (s *poolFallbackLeases) key(session string, p poolrouting.Plan) [32]byte {
	return sha256.Sum256([]byte(session + "\x00" + p.Revision + "\x00" + p.RequestedProvider + "\x00" + p.RequestedModel))
}
func (s *poolFallbackLeases) get(key [32]byte, now int64) (poolFallbackLease, bool) {
	shard := &s.shards[int(key[0])%len(s.shards)]
	shard.Lock()
	defer shard.Unlock()
	v, ok := shard.items[key]
	if ok && v.Until <= now {
		delete(shard.items, key)
		ok = false
	}
	return v, ok
}
func (s *poolFallbackLeases) put(key [32]byte, value poolFallbackLease, now int64) {
	shard := &s.shards[int(key[0])%len(s.shards)]
	shard.Lock()
	defer shard.Unlock()
	if shard.items == nil {
		shard.items = make(map[[32]byte]poolFallbackLease)
	}
	if old, ok := shard.items[key]; ok && old.Until > now {
		value.Until = old.Until
	} // never slide the five-minute deadline
	if len(shard.items) >= 256 {
		for k, v := range shard.items {
			if v.Until <= now {
				delete(shard.items, k)
			}
		}
	}
	if len(shard.items) >= 256 {
		for k := range shard.items {
			delete(shard.items, k)
			break
		}
	}
	shard.items[key] = value
}
func poolFailureReason(err error) string {
	if poolAssistantTerminalCapacity(err) {
		return "rate_limit"
	}
	var status ce.StatusError
	if errors.As(err, &status) && status.StatusCode() == 429 {
		return "rate_limit"
	}
	var ae *Error
	if errors.As(err, &ae) {
		switch ae.Code {
		case "model_at_capacity", "model_capacity_exhausted", "capacity_exhausted", "rate_limit_exceeded", "server_is_overloaded", "server_overloaded":
			return "rate_limit"
		}
	}
	return "upstream_failure"
}
func poolNoticeHeaders(h http.Header, notice poolRouteNotice) http.Header {
	next := h.Clone()
	if next == nil {
		next = make(http.Header)
	}
	raw, _ := json.Marshal(notice)
	next.Set(poolRouteNoticeHeader, base64.RawURLEncoding.EncodeToString(raw))
	return next
}
