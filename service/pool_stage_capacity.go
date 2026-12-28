package service

import (
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

type PoolModelCapacityKey struct {
	ChannelID       int
	Pool            poolwire.Pool
	Provider        string
	Model           string
	UpstreamModel   string
	RuntimeRevision string
}

type PoolPlanModelCapacityKey struct {
	ChannelID       int
	Pool            poolwire.Pool
	Provider        string
	Model           string
	RuntimeRevision string
}

// PoolRequestModelCapacityKey copies the request's admission identity while
// holding its owner lock. A refreshed directory cannot change this revision.
func PoolRequestModelCapacityKey(info *relaycommon.RelayInfo) (PoolPlanModelCapacityKey, bool) {
	if info == nil {
		return PoolPlanModelCapacityKey{}, false
	}
	owner, ok := info.Billing.(*PoolStageBillingSettler)
	if !ok || owner == nil {
		return PoolPlanModelCapacityKey{}, false
	}
	owner.mu.Lock()
	defer owner.mu.Unlock()
	if owner.info != info || info.RequestId == "" || owner.request.RequestID != info.RequestId || owner.request.UserID != info.UserId || owner.request.TokenID != info.TokenId || owner.request.PlanRevision == "" {
		return PoolPlanModelCapacityKey{}, false
	}
	var authorization poolRequestAuthorization
	if common.DecodeJsonStrict([]byte(owner.request.AuthorizationJSON), &authorization) != nil || authorization.ChannelID <= 0 || !poolChannelAllowed(authorization.ChannelID) {
		return PoolPlanModelCapacityKey{}, false
	}
	key := PoolPlanModelCapacityKey{ChannelID: authorization.ChannelID, Pool: poolwire.Pool(owner.request.RequestedPool), Provider: owner.request.RequestedProvider, Model: owner.request.RequestedModel, RuntimeRevision: owner.request.PlanRevision}
	if key.Model == "" || (key.Pool != poolwire.Virtual && key.Pool != poolwire.Owned) || key.Pool == poolwire.Owned && key.Provider == "" {
		return PoolPlanModelCapacityKey{}, false
	}
	return key, true
}

// PoolModelCapacityObservation is configured registry metadata, not an upstream
// probe, a tokenizer contract, an enforced output cap or dispatch authority.
type PoolModelCapacityObservation struct {
	Entry              poolwire.ModelCapacityEntry
	AggregationVersion int
	RuntimeRevision    string
	CapacityRevision   string
	ExpiresAt          time.Time
}

func poolManifestCapacity(manifest poolwire.Manifest) *poolwire.ModelCapacityProjection {
	capacity, ok := poolwire.ParseModelCapacityProjection(manifest.ModelCapacity, manifest.RuntimeRevision)
	if !ok {
		return nil
	}
	return &capacity
}

// LookupPoolModelCapacity reads only the existing authenticated manifest cache.
// Missing, stale or mismatched optional metadata returns unknown. Callers retain
// configured routing and legacy budgets; this function never refreshes or probes.
func LookupPoolModelCapacity(key PoolModelCapacityKey, now time.Time) (PoolModelCapacityObservation, bool) {
	snapshot := poolCapacitySnapshot(key.ChannelID, now)
	if snapshot == nil || key.RuntimeRevision == "" || snapshot.manifest.RuntimeRevision != key.RuntimeRevision {
		return PoolModelCapacityObservation{}, false
	}
	return poolCapacityEntry(snapshot, key.Pool, key.Provider, key.Model, key.UpstreamModel)
}

func poolCapacitySnapshot(channelID int, now time.Time) *poolManifestSnapshot {
	snapshot := poolManifest.Load()
	if channelID <= 0 || !poolChannelAllowed(channelID) || now.IsZero() || snapshot == nil || snapshot.capacity == nil || !snapshot.manifest.Ready || snapshot.capacity.RuntimeRevision != snapshot.manifest.RuntimeRevision || snapshot.manifest.ExpiresAt <= now.Unix() || snapshot.manifest.IssuedAt > now.Unix()+5 {
		return nil
	}
	return snapshot
}

func poolCapacityEntry(snapshot *poolManifestSnapshot, pool poolwire.Pool, provider, model, upstream string) (PoolModelCapacityObservation, bool) {
	for _, entry := range snapshot.capacity.Entries {
		if entry.Pool == pool && entry.Provider == provider && entry.Model == model && entry.UpstreamModel == upstream {
			return PoolModelCapacityObservation{Entry: entry, AggregationVersion: snapshot.capacity.AggregationVersion, RuntimeRevision: snapshot.manifest.RuntimeRevision, CapacityRevision: snapshot.capacity.Revision, ExpiresAt: time.Unix(snapshot.manifest.ExpiresAt, 0)}, true
		}
	}
	return PoolModelCapacityObservation{}, false
}

// LookupPoolPlanModelCapacities requires a complete signed membership list. A
// known subset is not a bound for an ordinary request that may select any stage.
func LookupPoolPlanModelCapacities(key PoolPlanModelCapacityKey, now time.Time) ([]PoolModelCapacityObservation, bool) {
	snapshot := poolCapacitySnapshot(key.ChannelID, now)
	if snapshot == nil || key.RuntimeRevision == "" || snapshot.manifest.RuntimeRevision != key.RuntimeRevision {
		return nil, false
	}
	for _, plan := range snapshot.capacity.Plans {
		if plan.Pool != key.Pool || plan.Provider != key.Provider || plan.Model != key.Model {
			continue
		}
		out := make([]PoolModelCapacityObservation, 0, len(plan.Stages))
		for _, stage := range plan.Stages {
			value, ok := poolCapacityEntry(snapshot, stage.Pool, stage.Provider, stage.Model, stage.UpstreamModel)
			if !ok {
				return nil, false
			}
			out = append(out, value)
		}
		return out, len(out) > 0
	}
	return nil, false
}

// LookupPoolExactModelCapacity observes the current signed runtime for an exact
// advanced target. Unknown stages count when detecting ambiguous upstreams.
// Model is the actual canonical model, not an inferred upstream alias.
func LookupPoolExactModelCapacity(channelID int, pool poolwire.Pool, provider, model string, now time.Time) (PoolModelCapacityObservation, bool) {
	snapshot := poolCapacitySnapshot(channelID, now)
	if snapshot == nil || provider == "" || model == "" {
		return PoolModelCapacityObservation{}, false
	}
	upstream := ""
	for _, plan := range snapshot.capacity.Plans {
		for _, stage := range plan.Stages {
			if stage.Pool == pool && stage.Provider == provider && stage.Model == model {
				if upstream != "" && upstream != stage.UpstreamModel {
					return PoolModelCapacityObservation{}, false
				}
				upstream = stage.UpstreamModel
			}
		}
	}
	if upstream == "" {
		return PoolModelCapacityObservation{}, false
	}
	return poolCapacityEntry(snapshot, pool, provider, model, upstream)
}
