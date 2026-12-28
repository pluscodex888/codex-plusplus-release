package config

import (
	"fmt"
	"strings"
)

type DirectCallStep struct {
	Provider string `json:"provider" yaml:"provider"`
	Model    string `json:"model" yaml:"model"`
	// Kind is required when a step deliberately crosses the category that owns
	// the public model.  It keeps old same-category chains byte compatible while
	// making a cross-vendor route explicit at the management boundary.
	Kind string `json:"kind,omitempty" yaml:"kind,omitempty"`
}

type DirectCallChain struct {
	Enabled bool             `json:"enabled" yaml:"enabled"`
	Steps   []DirectCallStep `json:"steps" yaml:"steps"`
}

// CanonicalizeDirectCallChain upgrades a legacy channel name/derived native
// auth ID to the persistent provider ID. It is intentionally pure so handlers
// can validate and persist the complete replacement atomically.
func CanonicalizeDirectCallChain(chain DirectCallChain, providers []DirectCallProvider) DirectCallChain {
	chain.Steps = append([]DirectCallStep(nil), chain.Steps...)
	for i := range chain.Steps {
		for _, provider := range providers {
			if provider.LegacyID != "" && chain.Steps[i].Provider == provider.LegacyID {
				chain.Steps[i].Provider = provider.ID
				break
			}
		}
	}
	return chain
}

// ValidateDirectCallChain validates the complete replacement before publication.
func ValidateDirectCallChain(kind string, chain DirectCallChain, providers []DirectCallProvider) error {
	// Built-in kinds are always accepted.  Compatible brands are discovered
	// from the configured provider catalogue, so validation must also accept a
	// kind represented by the provider slice; otherwise a dynamic provider can
	// be listed in the UI but can never persist its chain.
	normalizedKind := strings.ToLower(strings.TrimSpace(kind))
	knownKind := IsDirectCallKind(normalizedKind)
	if !knownKind {
		for _, provider := range providers {
			if strings.EqualFold(strings.TrimSpace(provider.Kind), normalizedKind) {
				knownKind = true
				break
			}
		}
	}
	if !knownKind {
		return fmt.Errorf("unsupported direct-call provider type")
	}
	if len(chain.Steps) > 16 || (chain.Enabled && len(chain.Steps) == 0) {
		return fmt.Errorf("enabled chain requires 1 to 16 steps")
	}
	seen := map[DirectCallStep]bool{}
	for _, step := range chain.Steps {
		if step.Provider == "" || step.Model == "" || seen[step] {
			return fmt.Errorf("empty or duplicate channel/model step")
		}
		seen[step] = true
		found := false
		for _, p := range providers {
			if p.ID != step.Provider && p.LegacyID != step.Provider {
				continue
			}
			providerKind := strings.ToLower(strings.TrimSpace(p.Kind))
			stepKind := strings.ToLower(strings.TrimSpace(step.Kind))
			// Existing callers pass the source-category catalogue.  A global
			// catalogue may contain a foreign category; require the explicit
			// step kind in that case so a typo cannot silently cross brands.
			if providerKind != normalizedKind && stepKind != providerKind {
				continue
			}
			if stepKind != "" && stepKind != providerKind {
				continue
			}
			if chain.Enabled && p.Disabled {
				return fmt.Errorf("selected channel is disabled")
			}
			for _, model := range p.Models {
				if model.Name == step.Model {
					found = true
					break
				}
			}
		}
		if !found {
			return fmt.Errorf("selected channel/model is unavailable in this provider group")
		}
	}
	return nil
}
