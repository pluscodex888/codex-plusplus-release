package management

import (
	"context"
	"sort"
	"strings"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolcatalog"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
	coreauth "github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/auth"
	"github.com/router-for-me/CLIProxyAPI/v7/sdk/cliproxy/executor"
)

// poolOwnedModels projects registered, storage-backed credentials only. It does
// not perform discovery, select a session card, or publish a scheduling change.
// Available is credential-level eligibility, not a guarantee of user admission.
func poolOwnedModels(manager *coreauth.Manager) []poolcatalog.OwnedModel {
	result := make([]poolcatalog.OwnedModel, 0)
	if manager == nil {
		return result
	}
	auths := manager.List()
	sort.Slice(auths, func(i, j int) bool { return auths[i].ID < auths[j].ID })
	groups := make(map[[2]string]*poolcatalog.OwnedModel)
	reg := registry.GetGlobalRegistry()
	selector := coreauth.FillFirstSelector{}
	for _, auth := range auths {
		if !poolOwnedCredential(auth) {
			continue
		}
		provider := strings.ToLower(strings.TrimSpace(auth.Provider))
		seen := make(map[string]bool)
		for _, model := range reg.GetModelsForClient(auth.ID) {
			if model == nil || strings.TrimSpace(model.ID) == "" || seen[model.ID] {
				continue
			}
			seen[model.ID] = true
			key := [2]string{provider, model.ID}
			entry := groups[key]
			if entry == nil {
				entry = &poolcatalog.OwnedModel{Provider: provider, PublicModel: model.ID, AuthIDs: []string{}, Capabilities: poolOwnedCapabilities(model)}
				groups[key] = entry
			} else {
				// Any registered card may serve this logical model. Only advertise
				// capabilities supported by every contributing registration.
				other := poolOwnedCapabilities(model)
				common := make([]string, 0, len(entry.Capabilities))
				for _, capability := range entry.Capabilities {
					for _, candidate := range other {
						if capability == candidate {
							common = append(common, capability)
							break
						}
					}
				}
				entry.Capabilities = common
			}
			entry.AuthIDs = append(entry.AuthIDs, auth.ID)
			entry.SourceCount++
			entry.Enabled = entry.Enabled || (!auth.Disabled && auth.Status != coreauth.StatusDisabled)
			// This stateless selector uses the existing model/quota/health rules
			// on a cloned credential. It has no affinity or admission side effects.
			selected, err := selector.Pick(context.Background(), provider, model.ID, executor.Options{}, []*coreauth.Auth{auth})
			entry.Available = entry.Available || err == nil && selected != nil
		}
	}
	for _, entry := range groups {
		if !entry.Available {
			entry.UnavailableReason = "credential_unavailable"
			if !entry.Enabled {
				entry.UnavailableReason = "credentials_disabled"
			}
		}
		result = append(result, *entry)
	}
	sort.Slice(result, func(i, j int) bool {
		if result[i].Provider != result[j].Provider {
			return result[i].Provider < result[j].Provider
		}
		return result[i].PublicModel < result[j].PublicModel
	})
	return result
}

func poolOwnedCapabilities(model *registry.ModelInfo) []string {
	capabilities := make([]string, 0, 3)
	if model == nil {
		return capabilities
	}
	seen := make(map[string]bool)
	for _, modality := range model.SupportedOutputModalities {
		switch strings.ToUpper(strings.TrimSpace(modality)) {
		case "TEXT":
			seen["text"] = true
		case "IMAGE":
			seen["image_generation"] = true
		case "AUDIO":
			seen["audio_generation"] = true
		case "VIDEO":
			seen["video_generation"] = true
		}
	}
	for _, parameter := range model.SupportedParameters {
		if strings.EqualFold(strings.TrimSpace(parameter), "tools") {
			seen["tools"] = true
		}
	}
	for capability := range seen {
		capabilities = append(capabilities, capability)
	}
	sort.Strings(capabilities)
	return capabilities
}

// poolOwnedCredential requires a loader-owned source marker. AuthSourceKind's
// filename/source heuristics are deliberately insufficient proof of ownership.
// Negative config/API-key/runtime evidence takes precedence over file metadata.
func poolOwnedCredential(auth *coreauth.Auth) bool {
	if auth == nil || strings.TrimSpace(auth.ID) == "" || strings.TrimSpace(auth.Provider) == "" {
		return false
	}
	if auth.AuthKind() == coreauth.AuthKindAPIKey {
		return false
	}
	for _, key := range []string{"api_key", "api-key", "apiKey"} {
		if strings.TrimSpace(auth.Attributes[key]) != "" {
			return false
		}
		if value, exists := auth.Metadata[key]; exists && value != nil && value != "" {
			return false
		}
	}
	for _, key := range []string{coreauth.AttributeRuntimeOnly, coreauth.AttributeAuthKind, coreauth.AttributeSource, coreauth.AttributeSourceBackend} {
		values := []string{auth.Attributes[key]}
		if value, ok := auth.Metadata[key].(string); ok {
			values = append(values, value)
		}
		if key == coreauth.AttributeRuntimeOnly && auth.Metadata[key] == true {
			return false
		}
		for _, value := range values {
			value = strings.ToLower(strings.TrimSpace(value))
			if key == coreauth.AttributeRuntimeOnly && value != "" && value != "false" && value != "0" {
				return false
			}
			if key == coreauth.AttributeAuthKind && (value == "apikey" || value == "api-key" || value == "api_key") {
				return false
			}
			if (key == coreauth.AttributeSource || key == coreauth.AttributeSourceBackend) &&
				(value == "config" || strings.HasPrefix(value, "config:") || value == "memory" || value == "runtime" || value == "runtime_only") {
				return false
			}
		}
	}
	// Config-generated IDs are authoritative negative evidence even if a
	// stale producer accidentally retained a storage source marker.
	if strings.Contains(strings.ToLower(auth.ID), ":apikey:") {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(auth.Attributes[coreauth.AttributeSourceBackend])) {
	case coreauth.AuthSourceFile, coreauth.AuthSourceGit, coreauth.AuthSourceObjectStore, coreauth.AuthSourcePostgres:
		return true
	default:
		return false
	}
}
