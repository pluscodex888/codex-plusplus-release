package redisqueue

import (
	"encoding/json"
	"slices"
	"time"

	log "github.com/sirupsen/logrus"
)

// EnqueueRelayAudit shares the durable usage transport, but the consumer must
// route record_type=cli_proxy_egress to disk only, never billing/statistics.
func EnqueueRelayAudit(record map[string]any) {
	if !Enabled() {
		return
	}
	payload, err := json.Marshal(record)
	if err != nil {
		log.Error("relay audit encode failed")
		return
	}
	global.mu.Lock()
	defer global.mu.Unlock()
	if !Enabled() {
		return
	}
	// Keep one backlog copy unless a subscriber actually accepted this audit.
	if !global.publishToSubscribersLocked(payload) {
		global.enqueueLocked(queueItem{payload: payload, relayAudit: true})
	}
}

// RefillRelayAuditSubscription hands retained audits to a reconnected usage
// subscriber. Polling and subscription recovery take ownership under the same
// lock. The live channel stays bounded even when the backlog spans batches.
// A true result asks the stream to call again after consuming more messages.
func RefillRelayAuditSubscription(messages <-chan []byte) bool {
	global.mu.Lock()
	defer global.mu.Unlock()
	global.pruneLocked(time.Now())
	if global.head == len(global.items) {
		return false
	}
	for _, subscriber := range global.subscribers {
		if subscriber != messages {
			continue
		}
		if len(subscriber) > cap(subscriber)/2 {
			return true
		}
		more := false
		tail := slices.DeleteFunc(global.items[global.head:], func(item queueItem) bool {
			if more || !item.relayAudit {
				return false
			}
			select {
			case subscriber <- item.payload:
				return true
			default:
				more = true
				return false
			}
		})
		global.items = global.items[:global.head+len(tail)]
		global.maybeCompactLocked()
		return more
	}
	return false
}
