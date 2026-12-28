package auth

import (
	"slices"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/config"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
)

func poolRuntimeAcceptedModels(cfg *config.PoolRoutingConfig, catalog poolcatalog.Snapshot) map[[2]string]poolcatalog.Model {
	wanted := map[[2]string]bool{}
	for _, model := range cfg.VirtualModels {
		steps, _ := poolcatalog.EffectiveVirtualSteps(model, catalog)
		for _, step := range steps {
			wanted[[2]string{step.ProviderID, step.UpstreamModel}] = true
		}
	}
	accepted := map[[2]string]poolcatalog.Model{}
	for _, provider := range catalog.Providers {
		for _, model := range provider.Models {
			key := [2]string{provider.ID, model.UpstreamModel}
			if wanted[key] && model.Selectable {
				model.Capabilities = slices.Clone(model.Capabilities)
				accepted[key] = model
			}
		}
	}
	return accepted
}

// Only an unchanged accepted configuration reaches this control-plane helper.
// Loss of capability evidence excludes the affected physical leaf; it must not
// revoke unrelated owned entries or grant the missing capability from history.
// Public catalog validation remains strict for new/edited configurations.
func poolRuntimeCapabilityCatalog(catalog poolcatalog.Snapshot, accepted map[[2]string]poolcatalog.Model) poolcatalog.Snapshot {
	result := catalog
	result.Providers = slices.Clone(catalog.Providers)
	for i, provider := range result.Providers {
		provider.Models = slices.Clone(provider.Models)
		for j, model := range provider.Models {
			old, ok := accepted[[2]string{provider.ID, model.UpstreamModel}]
			if !ok || !model.Selectable || model.CanonicalModel != old.CanonicalModel || model.Brand != old.Brand || model.BillingModel != old.BillingModel || model.PriceRevision != old.PriceRevision {
				continue
			}
			for _, capability := range old.Capabilities {
				if !slices.Contains(model.Capabilities, capability) {
					model.Selectable, model.Reason = false, "capability_evidence_unavailable"
					provider.Models[j] = model
					break
				}
			}
		}
		result.Providers[i] = provider
	}
	return result
}
