package model

import (
	"context"
	"errors"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
)

// PubliclyAvailable is the common policy for the model list and user ingress.
// Keep the existing cross-pool switch semantics; billing ratios are not grants.
func (entry ModelPoolCatalogEntry) PubliclyAvailable() bool {
	return !ratio_setting.IsCompactDerivedModel(entry.Model) &&
		!entry.DisabledInEveryPool() && operation_setting.IsGLMUserModelVisible(entry.Model)
}

// Protected by channelSyncLock. Store membership only: switches are read live,
// so an administrator disabling a model does not wait for a channel cache sync.
var publicModelPools map[string][]string
var publicModelCatalogError error

func publicModelPoolIndex(catalog []ModelPoolCatalogEntry) map[string][]string {
	index := make(map[string][]string, len(catalog))
	for _, entry := range catalog {
		index[entry.Model] = append([]string(nil), entry.Pools...)
	}
	return index
}

func publicModelInIndex(name string, index map[string][]string) bool {
	pools, exists := index[name]
	if !exists {
		return false
	}
	entry := ModelPoolCatalogEntry{Model: name, Pools: pools, PoolEnabled: make(map[string]bool, len(pools))}
	for _, pool := range pools {
		entry.PoolEnabled[pool] = !RelayPoolModelDisabled(pool, name)
	}
	return entry.PubliclyAvailable()
}

// IsPublicModelAvailable checks the exact public ID, never an upstream alias
// or a guessed model family. Reuse the channel snapshot on the hot path.
func IsPublicModelAvailable(ctx context.Context, name string) (bool, error) {
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		index, err := publicModelPools, publicModelCatalogError
		channelSyncLock.RUnlock()
		if err != nil {
			return false, err
		}
		if index != nil {
			return publicModelInIndex(name, index), nil
		}
	}
	if DB == nil {
		return false, errors.New("public model catalog unavailable")
	}
	catalog, err := GetEnabledModelPoolCatalogContext(ctx)
	if err != nil {
		return false, err
	}
	return publicModelInIndex(name, publicModelPoolIndex(catalog)), nil
}
