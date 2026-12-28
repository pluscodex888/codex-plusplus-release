package auth

import (
	"encoding/json"
	"os"
	"time"

	"github.com/router-for-me/CLIProxyAPI/v7/internal/poolrouting"
	"github.com/router-for-me/CLIProxyAPI/v7/internal/registry"
)

// PoolRuntimeManifestWithCapacity is used only after extension negotiation on
// the authenticated management endpoint. The legacy method stays byte-compatible.
func (m *Manager) PoolRuntimeManifestWithCapacity(now time.Time) (string, error) {
	return m.poolRuntimeManifest(now, true)
}

func (m *Manager) poolRuntimeManifest(now time.Time, includeCapacity bool) (string, error) {
	return m.poolRuntimeManifestExtensions(now, includeCapacity, false)
}

// This opt-in may be enabled only after CPA and every assistant target have
// upgraded readers. It is never inferred from this executable's version.
func (m *Manager) PoolRuntimeManifestWithNativeCandidates(now time.Time, includeCapacity bool) (string, error) {
	return m.poolRuntimeManifestExtensions(now, includeCapacity, os.Getenv("CLIENT_NATIVE_CANDIDATES_V2_ENABLED") == "true")
}

// PoolRuntimeManifestWithAdmissionRoutes is only used after explicit reader
// negotiation. Legacy readers retain their original signed manifest shape.
func (m *Manager) PoolRuntimeManifestWithAdmissionRoutes(now time.Time, includeCapacity, includeNative bool) (string, error) {
	return m.poolRuntimeManifestExtensions(now, includeCapacity, includeNative && os.Getenv("CLIENT_NATIVE_CANDIDATES_V2_ENABLED") == "true", true)
}

func (m *Manager) PoolRuntimeManifestWithClaudeProviderTypes(now time.Time, includeCapacity, includeNative, includeAdmission bool) (string, error) {
	return m.poolRuntimeManifestExtensions(now, includeCapacity, includeNative && os.Getenv("CLIENT_NATIVE_CANDIDATES_V2_ENABLED") == "true", includeAdmission, true)
}

func (m *Manager) poolRuntimeManifestExtensions(now time.Time, includeCapacity, includeNative bool, admission ...bool) (string, error) {
	s := m.poolRuntime.Load()
	if s == nil || !s.expires.After(now.Add(5*time.Second)) {
		return "", ErrPoolRuntimeUnavailable
	}
	expires := now.Add(5 * time.Minute)
	if s.expires.Before(expires) {
		expires = s.expires
	}
	manifest := poolrouting.Manifest{Version: 1, KeyID: s.services.settings.KeyID, RuntimeRevision: s.revision, Ready: true, Entries: append([]poolrouting.ManifestEntry(nil), s.plan.ManifestEntries()...), IssuedAt: now.Unix(), ExpiresAt: expires.Unix(), AssistantEnvelope: true, PurposeTargets: append([]poolrouting.PurposeTarget(nil), s.purposeTargets...)}
	if len(admission) > 0 && admission[0] {
		manifest.AdmissionRoutes = s.plan.Entries()
	}
	includeClaude := len(admission) > 1 && admission[1]
	legacy, err := poolrouting.SignManifest(manifest, s.services.key)
	if err != nil || (!includeCapacity && !includeNative && !includeClaude) {
		return legacy, err
	}
	if includeCapacity {
		manifest.ModelCapacity = poolCapacityProjection(s, m.List(), registry.GetGlobalRegistry().GetClientModelCapacity)
	}
	if includeNative {
		manifest.ClientNativeCandidates, err = json.Marshal(poolrouting.ClientNativeCandidatesCapability{
			Version: 2, RuntimeRevision: s.revision, MaxCandidates: 2, MaxBodyBytes: 16 << 20,
			Paths: []string{"/v1/responses", "/v1/server-assistant/responses"},
		})
		if err != nil {
			return legacy, nil
		}
	}
	if includeClaude {
		manifest.ClaudeProviderTypes = append(json.RawMessage(nil), s.claudeProviderTypes...)
	}
	if (len(manifest.ModelCapacity) == 0 && len(manifest.ClientNativeCandidates) == 0 && len(manifest.ClaudeProviderTypes) == 0) || m.poolRuntime.Load() != s {
		return legacy, nil
	}
	extended, err := poolrouting.SignManifest(manifest, s.services.key)
	if err != nil {
		return legacy, nil
	}
	// The optional block must not make an otherwise usable manifest exceed
	// New API's existing complete-envelope resource bound.
	envelope, err := json.Marshal(struct {
		Assertion string `json:"assertion"`
	}{extended})
	if err != nil || len(envelope) > 1<<20 {
		return legacy, nil
	}
	return extended, nil
}

type poolCapacityReader func(string, string) (registry.ClientModelCapacity, bool)

// This projection observes configured candidates; it does not choose a card,
// reserve an invocation or establish live upstream capability. Owned routes
// include all enabled owned auths for the executor, even when a narrower user
// admission rule could exclude one. Unknown metadata therefore stays conservative.
func poolCapacityProjection(s *poolRuntimeSnapshot, auths []*Auth, read poolCapacityReader) json.RawMessage {
	if s == nil || s.plan == nil || read == nil {
		return nil
	}
	owned := map[string][]string{}
	for _, auth := range auths {
		if auth != nil && auth.ID != "" && !auth.Disabled && auth.Status != StatusDisabled && poolAdmissionOwnedSource(auth) {
			provider := executorKeyFromAuth(auth)
			owned[provider] = append(owned[provider], auth.ID)
		}
	}
	seen := map[[4]string]bool{}
	entries := []poolrouting.ModelCapacityEntry{}
	plans := []poolrouting.ModelCapacityPlan{}
	stageCount := 0
	requested := s.plan.Entries()
	// Virtual lookup ignores the requested provider, but New API signs the
	// provider from its exact admission manifest. Publish those identities too.
	for _, admission := range s.plan.ManifestEntries() {
		if admission.Pool == poolrouting.Virtual {
			if _, ok := s.plan.Lookup(admission.Pool, admission.Provider, admission.Model); ok {
				requested = append(requested, admission)
			}
		}
	}
	planKeys := map[[3]string]bool{}
	for _, entry := range requested {
		planKey := [3]string{string(entry.Pool), entry.Provider, entry.Model}
		if planKeys[planKey] {
			continue
		}
		planKeys[planKey] = true
		if len(planKeys) > poolrouting.ModelCapacityMaxEntries {
			return nil
		}
		plan, found := s.plan.Lookup(entry.Pool, entry.Provider, entry.Model)
		if !found {
			return nil
		}
		stages := append([]poolrouting.Stage(nil), plan.Stages...)
		if entry.Pool == poolrouting.Owned {
			// Existing user isolation can execute the owned entry even when the
			// configured chain contains only virtual stages. Include that union.
			stages = append(stages, plan.Suspend("capacity_observation").Stages...)
		}
		membership := poolrouting.ModelCapacityPlan{Pool: entry.Pool, Provider: entry.Provider, Model: entry.Model}
		members := map[[4]string]bool{}
		for _, stage := range stages {
			key := [4]string{string(stage.Pool), stage.ProviderID, stage.ActualModel, stage.UpstreamModel}
			if !members[key] {
				members[key] = true
				membership.Stages = append(membership.Stages, poolrouting.ModelCapacityStage{Pool: stage.Pool, Provider: stage.ProviderID, Model: stage.ActualModel, UpstreamModel: stage.UpstreamModel})
				stageCount++
				if stageCount > poolrouting.ModelCapacityMaxPlanStages {
					return nil
				}
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			if len(seen) > poolrouting.ModelCapacityMaxEntries {
				return nil
			}
			executor, registryModel := stage.ProviderID, stage.UpstreamModel
			ids := owned[executor]
			if stage.Pool == poolrouting.Virtual {
				target, ok := s.physical[[2]string{stage.ProviderID, stage.UpstreamModel}]
				if !ok {
					continue
				}
				executor, registryModel, ids = target.Executor, target.SelectionModel, target.AuthIDs
			}
			if capacity, ok := poolCapacityAggregate(stage, executor, registryModel, ids, read); ok {
				entries = append(entries, capacity)
			}
		}
		plans = append(plans, membership)
	}
	return poolrouting.EncodeModelCapacityProjection(s.revision, entries, plans...)
}

func poolCapacityAggregate(stage poolrouting.Stage, executor, registryModel string, ids []string, read poolCapacityReader) (poolrouting.ModelCapacityEntry, bool) {
	e := poolrouting.ModelCapacityEntry{Pool: stage.Pool, Provider: stage.ProviderID, Model: stage.ActualModel, UpstreamModel: stage.UpstreamModel, Executor: executor, RegistryModel: registryModel}
	if executor == "" || registryModel == "" || len(ids) == 0 || len(ids) > 4096 || read == nil {
		return e, false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" {
			return e, false
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		capacity, found := read(id, registryModel)
		if !found || capacity.ClientID != id || capacity.ModelID != registryModel || capacity.Provider != executor {
			// Do not treat the remaining known candidates as a complete bound.
			return e, false
		}
		values := [4]int64{int64(capacity.ContextLength), int64(capacity.InputTokenLimit), int64(capacity.OutputTokenLimit), int64(capacity.MaxCompletionTokens)}
		if value := values[1]; value > 0 && (e.KnownInputTokenLimit == 0 || value < e.KnownInputTokenLimit) {
			e.KnownInputTokenLimit = value
		}
		if value := values[2]; value > e.KnownOutputTokenLimit {
			e.KnownOutputTokenLimit = value
		}
		fields := [4]*int64{&e.ContextLength, &e.InputTokenLimit, &e.OutputTokenLimit, &e.MaxCompletionTokens}
		for i, field := range fields {
			value := values[i]
			if value < 0 {
				value = 0
			}
			if e.CandidateCount == 0 {
				*field = value
			} else if *field == 0 || value == 0 {
				*field = 0
			} else if (i < 2 && value < *field) || (i >= 2 && value > *field) {
				*field = value
			}
		}
		e.CandidateCount++
	}
	return e, e.CandidateCount > 0 && (e.ContextLength > 0 || e.InputTokenLimit > 0 || e.OutputTokenLimit > 0 || e.MaxCompletionTokens > 0)
}
