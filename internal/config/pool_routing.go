package config

import (
	"fmt"
	"strings"
	"unicode"
)

const PoolRoutingSchemaVersion = 1

// PoolRoutingConfig describes finite owned-to-virtual routes. It does not enable
// execution by itself; availability and admission are checked separately.
type PoolRoutingConfig struct {
	SchemaVersion int                `yaml:"schema-version" json:"schema-version"`
	VirtualModels []PoolVirtualModel `yaml:"virtual-models" json:"virtual-models"`
	ProviderOrder map[string]int     `yaml:"provider-order" json:"provider-order"`
	OwnedBindings []PoolOwnedBinding `yaml:"owned-bindings" json:"owned-bindings"`
}

type PoolChainRef struct {
	Kind  string `yaml:"kind" json:"kind"`
	Model string `yaml:"model" json:"model"`
}

type PoolVirtualModel struct {
	DirectCall             *PoolChainRef     `yaml:"direct-call,omitempty" json:"direct-call,omitempty"`
	ID                     string            `yaml:"id" json:"id"`
	Brand                  string            `yaml:"brand" json:"brand"`
	PublicModel            string            `yaml:"public-model" json:"public-model"`
	OrderedFallbackEnabled bool              `yaml:"ordered-fallback-enabled" json:"ordered-fallback-enabled"`
	Steps                  []PoolVirtualStep `yaml:"steps" json:"steps"`
}

type PoolVirtualStep struct {
	ProviderID    string `yaml:"provider-id" json:"provider-id"`
	UpstreamModel string `yaml:"upstream-model" json:"upstream-model"`
}

type PoolOwnedBinding struct {
	OwnedProvider  string `yaml:"owned-provider" json:"owned-provider"`
	OwnedModel     string `yaml:"owned-model" json:"owned-model"`
	Enabled        bool   `yaml:"enabled" json:"enabled"`
	Mode           string `yaml:"mode" json:"mode"`
	VirtualModelID string `yaml:"virtual-model-id" json:"virtual-model-id"`
}

// ValidatePoolRouting checks structure only. It never guesses a model, expands a
// brand wildcard, or changes the supplied configuration. Catalog validation must
// additionally verify each physical channel and exact upstream model.
func ValidatePoolRouting(cfg *PoolRoutingConfig) error {
	if cfg == nil {
		return nil
	}
	if cfg.SchemaVersion != PoolRoutingSchemaVersion {
		return fmt.Errorf("unsupported pool-routing schema-version")
	}
	models := make(map[string]bool, len(cfg.VirtualModels))
	// Public model IDs are the external request key.  The request does not
	// carry a brand discriminator, so accepting the same ID under two brands
	// would make compilation's O(1) lookup overwrite one route nondeterministically.
	// Require an explicit, distinct public alias instead of silently choosing a
	// brand by config order.
	public := make(map[string]bool, len(cfg.VirtualModels))
	for i, model := range cfg.VirtualModels {
		if !validPoolID(model.ID) || !validPoolID(model.Brand) || !validPoolExactModel(model.PublicModel) {
			return fmt.Errorf("virtual-models[%d]: invalid exact identity", i)
		}
		if models[model.ID] || public[model.PublicModel] {
			return fmt.Errorf("virtual-models[%d]: duplicate ID or brand/public-model entry", i)
		}
		models[model.ID], public[model.PublicModel] = true, true
		if ref := model.DirectCall; ref != nil && (!validPoolID(ref.Kind) || strings.TrimSpace(ref.Model) == "" || strings.TrimSpace(ref.Model) != ref.Model || len(ref.Model) > 512 || strings.IndexFunc(ref.Model, unicode.IsControl) >= 0) {
			return fmt.Errorf("virtual-models[%d]: invalid direct-call reference", i)
		}
		if (model.DirectCall == nil && len(model.Steps) == 0) || len(model.Steps) > 16 {
			return fmt.Errorf("virtual-models[%d]: requires 1 to 16 physical steps", i)
		}
		seen := make(map[PoolVirtualStep]bool, len(model.Steps))
		for j, step := range model.Steps {
			if !validPoolID(step.ProviderID) || !validPoolExactModel(step.UpstreamModel) || seen[step] {
				return fmt.Errorf("virtual-models[%d].steps[%d]: invalid or duplicate physical step", i, j)
			}
			seen[step] = true
		}
	}
	for i, model := range cfg.VirtualModels {
		for j, step := range model.Steps {
			if models[step.ProviderID] || models[step.UpstreamModel] {
				return fmt.Errorf("virtual-models[%d].steps[%d]: nested virtual routes are forbidden", i, j)
			}
		}
	}
	for id, order := range cfg.ProviderOrder {
		if !validPoolID(id) || models[id] || order < 0 || order > 1_000_000_000 {
			return fmt.Errorf("provider-order: invalid physical provider identity or order")
		}
	}
	bindings := make(map[[2]string]bool, len(cfg.OwnedBindings))
	for i, binding := range cfg.OwnedBindings {
		if !validPoolID(binding.OwnedProvider) || !validPoolExactModel(binding.OwnedModel) ||
			!validPoolID(binding.VirtualModelID) || !models[binding.VirtualModelID] {
			return fmt.Errorf("owned-bindings[%d]: invalid exact identity or missing virtual target", i)
		}
		if binding.Mode != "fallback" && binding.Mode != "prepend" {
			return fmt.Errorf("owned-bindings[%d]: mode must be fallback or prepend", i)
		}
		key := [2]string{strings.ToLower(binding.OwnedProvider), binding.OwnedModel}
		if bindings[key] || models[binding.OwnedProvider] || models[binding.OwnedModel] {
			return fmt.Errorf("owned-bindings[%d]: duplicate or nested binding", i)
		}
		bindings[key] = true
	}
	return nil
}

func validPoolID(value string) bool {
	if len(value) == 0 || len(value) > 128 {
		return false
	}
	for i, c := range []byte(value) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') {
			continue
		}
		if i == 0 || (c != '-' && c != '_' && c != '.') {
			return false
		}
	}
	return true
}

func validPoolExactModel(value string) bool {
	if value == "" || len(value) > 512 || strings.ContainsAny(value, "*?[]{}\\") {
		return false
	}
	for _, c := range value {
		if unicode.IsSpace(c) || unicode.IsControl(c) {
			return false
		}
	}
	return true
}
