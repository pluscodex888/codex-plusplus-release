package service

import (
	"os"
	"time"
)

// ObservePoolPlanModelCapacityKey freezes an optional configured observation
// for a channel/model already selected by authenticated relay middleware.
// Native compact has no outer pool billing owner. This reads the same signed
// directory used by admission; it creates no reservation, route, or dispatch
// permission. Ambiguous models and missing capacity remain unknown.
func ObservePoolPlanModelCapacityKey(channelID int, model string, now time.Time) (PoolPlanModelCapacityKey, bool) {
	if os.Getenv("POOL_ROUTING_EXECUTION_ENABLED") != "true" {
		return PoolPlanModelCapacityKey{}, false
	}
	snapshot := poolCapacitySnapshot(channelID, now)
	entry, ok := poolManifestEntryForModel(snapshot, model)
	if !ok {
		return PoolPlanModelCapacityKey{}, false
	}
	return PoolPlanModelCapacityKey{ChannelID: channelID, Pool: entry.Pool, Provider: entry.Provider, Model: entry.Model, RuntimeRevision: snapshot.manifest.RuntimeRevision}, true
}
