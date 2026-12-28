package service

import (
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/pkg/poolwire"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// ClaudeProviderTypeForRelay reads only the authenticated runtime snapshot.
// It does not probe a model, authorize dispatch, or trust request metadata.
// Unknown is deliberately distinct from official: a Claude name/protocol does
// not prove that the target implements Anthropic's signed compaction contract.
func ClaudeProviderTypeForRelay(info *relaycommon.RelayInfo, modelName string) string {
	return claudeProviderTypeForRelayAt(info, modelName, time.Now())
}

func claudeProviderTypeForRelayAt(info *relaycommon.RelayInfo, modelName string, now time.Time) string {
	const unknown = "unknown"
	if info == nil || info.ChannelMeta == nil || !poolChannelAllowed(info.ChannelId) ||
		modelName == "" || strings.TrimSpace(modelName) != modelName {
		return unknown
	}
	snapshot := poolManifest.Load()
	if snapshot == nil || snapshot.claudeTypes == nil ||
		snapshot.manifest.IssuedAt <= 0 || snapshot.manifest.IssuedAt > now.Unix()+5 ||
		snapshot.manifest.ExpiresAt <= now.Unix() || snapshot.manifest.ExpiresAt <= snapshot.manifest.IssuedAt ||
		snapshot.manifest.ExpiresAt-snapshot.manifest.IssuedAt > 600 ||
		snapshot.claudeTypes.RuntimeRevision != snapshot.manifest.RuntimeRevision || snapshot.manifest.RuntimeRevision == "" {
		return unknown
	}
	endpoint, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || snapshot.sourceOrigin == "" || snapshot.sourceOrigin != clientPoolNativeOrigin(endpoint) {
		return unknown
	}
	var pool poolwire.Pool
	provider := ""
	routeModel := modelName
	if info.PoolRoutingActive {
		pool, provider = poolwire.Pool(info.PoolRequestedPool), info.PoolRequestedProvider
		if !snapshot.manifest.Ready || (pool != poolwire.Virtual && pool != poolwire.Owned) || info.PoolPlanRevision != snapshot.manifest.RuntimeRevision {
			return unknown
		}
		// The authenticated pool plan remains keyed by its public model even
		// after the channel's server-side mapping updates the outbound body.
		// Accept only the mapping relationship already resolved by the relay;
		// an arbitrary different body model cannot borrow this plan's type.
		if info.PoolRequestedModel != modelName && (!info.IsModelMapped || info.UpstreamModelName != modelName || info.OriginModelName != info.PoolRequestedModel) {
			return unknown
		}
		routeModel = info.PoolRequestedModel
		// Match the exact signed plan entry. The optional directory proves its
		// type independently; a same-named entry for another provider cannot.
		if !claudeProviderPoolEntryMatches(snapshot, pool, provider, routeModel) {
			return unknown
		}
	}
	for _, route := range snapshot.claudeTypes.Routes {
		if route.Pool != pool || route.Provider != provider || route.Model != routeModel {
			continue
		}
		kind := ""
		for _, target := range route.Targets {
			if target.ProviderType != "official" && target.ProviderType != "kiro" || kind != "" && kind != target.ProviderType {
				return unknown
			}
			kind = target.ProviderType
		}
		if kind != "" {
			return kind
		}
		return unknown
	}
	return unknown
}

func claudeProviderPoolEntryMatches(snapshot *poolManifestSnapshot, pool poolwire.Pool, provider, modelName string) bool {
	if snapshot.manifest.AdmissionRoutes != nil {
		for _, entry := range snapshot.manifest.AdmissionRoutes {
			if entry.Pool == pool && entry.Provider == provider && entry.Model == modelName {
				return true
			}
		}
	}
	_, ok := snapshot.entries[poolManifestEntryKey(poolwire.ManifestEntry{Pool: pool, Provider: provider, Model: modelName})]
	return ok
}
